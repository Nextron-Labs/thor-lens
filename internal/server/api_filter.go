package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/rs/zerolog/log"
)

// The event list, the facet counts and the histograms are views of one filter.
// This file is the only place that reads that filter from a request, so a new
// filter parameter is added once and every endpoint applies it.

// eventFilterParameters are the query parameters that parseEventFilter reads,
// and data_version, which WithQuerySnapshot reads on every case route.
var eventFilterParameters = []string{
	"bookmarked", "bookmarked_by", "commented", "commented_by", "data_version", "detection_bearing",
	"from", "has_reasons", "hostname", "hostnames", "max_date", "max_score", "min_date", "min_score",
	"object_type", "object_type_mode", "object_types", "q", "record_kind", "record_kind_mode", "record_kinds",
	"scan_state", "scan_state_mode", "scan_states", "tag", "tag_logic", "tagged", "tagged_by", "tags",
	"time_basis", "time_basis_mode", "time_bases", "time_kind_mode", "time_kinds", "to",
}

// The parameters that each endpoint reads besides the event filter. The
// histograms never read include_untimed, but the web UI sends it with every
// filter.
var (
	eventListParameters      = []string{"include_untimed", "limit", "offset", "selected_event_id", "selected_event_ts", "sort_by", "sort_direction"}
	filteredCountsParameters = []string{"include_untimed"}
	histogramParameters      = []string{"bucket", "include_untimed"}
)

// rejectUnknownParameters refuses a request that has a query parameter which
// neither the event filter nor the endpoint reads, and names the accepted
// ones: the endpoint would ignore it, and a misspelled filter would answer
// with the unfiltered evidence.
func rejectUnknownParameters(r *http.Request, endpointParameters []string) *apiError {
	var unknown []string
	for name := range r.URL.Query() {
		if !slices.Contains(eventFilterParameters, name) && !slices.Contains(endpointParameters, name) {
			unknown = append(unknown, strconv.Quote(name))
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	accepted := append(slices.Clone(eventFilterParameters), endpointParameters...)
	sort.Strings(accepted)
	noun := "parameter"
	if len(unknown) > 1 {
		noun = "parameters"
	}
	return badRequest(fmt.Sprintf("unknown query %s %s; %s accepts %s",
		noun, strings.Join(unknown, ", "), r.URL.Path, strings.Join(accepted, ", ")))
}

// annotationFilter is one annotation kind of an event query: present keeps only
// events with at least one such annotation, origins narrows that to annotations
// written by humans or agents.
type annotationFilter struct {
	present bool
	origins []string
}

// annotationScope holds the annotation filters of an event query as the client
// sent them. resolveAnnotationScope turns it into event IDs.
type annotationScope struct {
	tags       []string
	tagLogic   string
	bookmarked annotationFilter
	tagged     annotationFilter
	commented  annotationFilter
}

// parseEventFilter reads the filter shared by the event list, the facet counts
// and the histograms into one storage filter, so that every endpoint applies
// the exact same scope. Annotation filters are converted to event IDs. empty
// reports that they matched no event at all, so the caller can answer without
// querying.
//
// include_untimed is not part of it: only the list and the counts read it, the
// histograms never show untimed evidence.
func (h *APIHandler) parseEventFilter(r *http.Request) (storage.EventsFilter, bool, *apiError) {
	filter, scope, err := parseEventFilterQuery(r)
	if err != nil {
		return filter, false, badRequest(err.Error())
	}
	ids, constrained, apiErr := h.resolveAnnotationScope(scope)
	if apiErr != nil {
		return filter, false, apiErr
	}
	if constrained && len(ids) == 0 {
		return filter, true, nil
	}
	filter.EventIDs = ids
	if filter.ExclusionPatterns, err = h.annotations.GetExclusionPatterns(); err != nil {
		log.Error().Err(err).Msg("Failed to get exclusion patterns")
		return filter, false, internalError("Failed to apply exclusion filters")
	}
	if filter.Scan, err = h.resolveScanFilter(r); err != nil {
		return filter, false, badRequest(err.Error())
	}
	return filter, false, nil
}

// parseEventFilterQuery validates the filter parameters and leaves every
// lookup to parseEventFilter: it touches no storage. A hostname is compared
// with the stored spelling the hostname facet shows, so hostname and
// hostnames keep the blanks around a value.
func parseEventFilterQuery(r *http.Request) (storage.EventsFilter, annotationScope, error) {
	queryValues := r.URL.Query()
	filter := storage.EventsFilter{
		From:           queryValues.Get("from"),
		To:             queryValues.Get("to"),
		MinDate:        queryValues.Get("min_date"),
		MaxDate:        queryValues.Get("max_date"),
		ObjectType:     queryValues.Get("object_type"),
		ObjectTypes:    splitTrimmed(queryValues.Get("object_types"), ","),
		ObjectTypeMode: queryValues.Get("object_type_mode"),
		TimeKinds:      splitTrimmed(queryValues.Get("time_kinds"), ","),
		TimeKindMode:   queryValues.Get("time_kind_mode"),
		TimeBases:      splitQueryList(r, "time_bases", "time_basis"),
		TimeBasisMode:  queryValues.Get("time_basis_mode"),
		RecordKinds:    splitQueryList(r, "record_kinds", "record_kind"),
		RecordKindMode: queryValues.Get("record_kind_mode"),
		Search:         queryValues.Get("q"),
		Hostname:       queryValues.Get("hostname"),
		Hostnames:      splitVerbatim(queryValues.Get("hostnames"), ","),
	}
	if filter.ObjectType != "" && len(filter.ObjectTypes) > 0 {
		return filter, annotationScope{}, errors.New("object_type and object_types cannot be combined")
	}
	if filter.Hostname != "" && len(filter.Hostnames) > 0 {
		return filter, annotationScope{}, errors.New("hostname and hostnames cannot be combined")
	}
	if err := validateRangeQuery("from", filter.From, "to", filter.To); err != nil {
		return filter, annotationScope{}, err
	}
	if err := validateRangeQuery("min_date", filter.MinDate, "max_date", filter.MaxDate); err != nil {
		return filter, annotationScope{}, err
	}
	for _, mode := range []struct {
		value *string
		name  string
	}{
		{&filter.ObjectTypeMode, "object_type_mode"},
		{&filter.TimeKindMode, "time_kind_mode"},
		{&filter.TimeBasisMode, "time_basis_mode"},
		{&filter.RecordKindMode, "record_kind_mode"},
	} {
		if *mode.value == "" {
			*mode.value = "include"
		}
		if err := validateEnum(*mode.value, mode.name, "include", "exclude"); err != nil {
			return filter, annotationScope{}, err
		}
	}

	minScore, err := parseScoreQuery(r, "min_score", 0)
	if err != nil {
		return filter, annotationScope{}, err
	}
	filter.MinScore = minScore
	if queryValues.Has("max_score") {
		maxScore, err := parseScoreQuery(r, "max_score", 0)
		if err != nil {
			return filter, annotationScope{}, err
		}
		filter.MaxScore = &maxScore
	}
	filter.DetectionBearing, err = parseAliasedOptionalBoolQuery(r, "detection_bearing", "has_reasons")
	if err != nil {
		return filter, annotationScope{}, err
	}
	scope, err := parseAnnotationScope(r)
	return filter, scope, err
}

// parseAnnotationScope reads the tag, bookmark and comment filters. Each kind
// has a "has any" flag and an origin list; all flags are validated before the
// origin lists.
func parseAnnotationScope(r *http.Request) (annotationScope, error) {
	queryValues := r.URL.Query()
	scope := annotationScope{
		tags:     splitTrimmed(queryValues.Get("tags"), ","),
		tagLogic: queryValues.Get("tag_logic"),
	}
	// A tag name may contain a comma, which the comma-separated tags parameter
	// splits. tag is repeated once per tag instead and is what the UI sends.
	if tags := queryList(r, "tag"); len(tags) > 0 {
		if len(scope.tags) > 0 {
			return scope, errors.New("tag and tags cannot be combined")
		}
		scope.tags = tags
	}
	if scope.tagLogic == "" {
		scope.tagLogic = "or"
	}
	if err := validateEnum(scope.tagLogic, "tag_logic", "and", "or"); err != nil {
		return scope, err
	}
	var err error
	if scope.bookmarked.present, err = parseBoolQuery(r, "bookmarked"); err != nil {
		return scope, err
	}
	if scope.tagged.present, err = parseBoolQuery(r, "tagged"); err != nil {
		return scope, err
	}
	if scope.commented.present, err = parseBoolQuery(r, "commented"); err != nil {
		return scope, err
	}
	if scope.bookmarked.origins, err = parseAnnotationCategoriesQuery(r, "bookmarked_by"); err != nil {
		return scope, err
	}
	if scope.tagged.origins, err = parseAnnotationCategoriesQuery(r, "tagged_by"); err != nil {
		return scope, err
	}
	if scope.commented.origins, err = parseAnnotationCategoriesQuery(r, "commented_by"); err != nil {
		return scope, err
	}
	return scope, nil
}

// resolveAnnotationScope returns the IDs of the events that satisfy every
// requested annotation filter. constrained is false when none was requested.
func (h *APIHandler) resolveAnnotationScope(scope annotationScope) (ids []string, constrained bool, apiErr *apiError) {
	for _, filter := range []struct {
		name   string
		active bool
		load   func() ([]string, error)
	}{
		{"tag", len(scope.tags) > 0, func() ([]string, error) {
			return h.annotations.GetEventIDsByTags(scope.tags, scope.tagLogic)
		}},
		{"bookmark", scope.bookmarked.present || len(scope.bookmarked.origins) > 0, func() ([]string, error) {
			return h.annotations.GetBookmarkedEventIDsByCategories(scope.bookmarked.origins)
		}},
		// "any tag" is implied by a tag filter, but an origin restriction is not.
		{"tagged", (scope.tagged.present && len(scope.tags) == 0) || len(scope.tagged.origins) > 0, func() ([]string, error) {
			return h.annotations.GetTaggedEventIDsByCategories(scope.tagged.origins)
		}},
		{"commented", scope.commented.present || len(scope.commented.origins) > 0, func() ([]string, error) {
			return h.annotations.GetCommentedEventIDsByCategories(scope.commented.origins)
		}},
	} {
		if !filter.active {
			continue
		}
		found, err := filter.load()
		if err != nil {
			log.Error().Err(err).Str("filter", filter.name).Msg("Failed to apply annotation filter")
			return nil, false, internalError("Failed to apply " + filter.name + " filter")
		}
		if constrained {
			ids = intersectSlices(ids, found)
		} else {
			ids, constrained = found, true
		}
	}
	return ids, constrained, nil
}

// eventPage is the paging, ordering and selection part of an event list request.
type eventPage struct {
	limit           int
	offset          int
	sortBy          string
	sortDescending  bool
	selectedEventID string
	selectedEventTS string
}

// parseEventPage reads and validates the list-only parameters.
func parseEventPage(r *http.Request) (eventPage, *apiError) {
	queryValues := r.URL.Query()
	page := eventPage{
		sortBy:          queryValues.Get("sort_by"),
		selectedEventID: queryValues.Get("selected_event_id"),
		selectedEventTS: queryValues.Get("selected_event_ts"),
	}
	if page.selectedEventID != "" && !apiEventIDPattern.MatchString(page.selectedEventID) {
		return page, badRequest("invalid selected event ID")
	}
	if page.selectedEventTS != "" {
		if page.selectedEventID == "" {
			return page, badRequest("selected_event_ts requires selected_event_id")
		}
		if _, err := validateTimestampQuery("selected_event_ts", page.selectedEventTS); err != nil {
			return page, badRequest(err.Error())
		}
	}
	if page.sortBy == "" {
		page.sortBy = "timestamp"
	}
	if err := validateEnum(page.sortBy, "sort_by", "timestamp", "score", "observation"); err != nil {
		return page, badRequest(err.Error())
	}
	sortDirection := queryValues.Get("sort_direction")
	if sortDirection == "" {
		sortDirection = "asc"
	}
	if err := validateEnum(sortDirection, "sort_direction", "asc", "desc"); err != nil {
		return page, badRequest(err.Error())
	}
	page.sortDescending = sortDirection == "desc"

	var err error
	if page.limit, err = parseIntQuery(r, "limit", 100, 1, 2000); err != nil {
		return page, badRequest(err.Error())
	}
	if page.offset, err = parseIntQuery(r, "offset", 0, 0, 10_000_000); err != nil {
		return page, badRequest(err.Error())
	}
	return page, nil
}
