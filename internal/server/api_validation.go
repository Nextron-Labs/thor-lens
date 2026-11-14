package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

const maxRequestBodyBytes = 1 << 20

var apiEventIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

func decodeJSONBody(w http.ResponseWriter, r *http.Request, target interface{}) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return fmt.Errorf("request body must contain one JSON object")
		}
		return err
	}
	return nil
}

// writeBodyError answers a request whose body decodeJSONBody refused: 413
// when the body is larger than maxRequestBodyBytes, else 400 with message.
func writeBodyError(w http.ResponseWriter, err error, message string) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("Request body must not exceed %d bytes", maxRequestBodyBytes))
		return
	}
	writeError(w, http.StatusBadRequest, message)
}

func parseIntQuery(r *http.Request, name string, fallback, minValue, maxValue int) (int, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < minValue || (maxValue > 0 && value > maxValue) {
		return 0, fmt.Errorf("%s must be an integer between %d and %d", name, minValue, maxValue)
	}
	return value, nil
}

// parseBucketQuery reads the histogram bucket size, defaulting to hour. The
// allowed values are the ones the web UI offers: anything else would reach
// DuckDB's date_trunc, which also accepts units such as microseconds.
func parseBucketQuery(r *http.Request) (string, error) {
	bucket := r.URL.Query().Get("bucket")
	if bucket == "" {
		return "hour", nil
	}
	if err := validateEnum(bucket, "bucket", "minute", "hour", "day", "week", "month", "year"); err != nil {
		return "", err
	}
	return bucket, nil
}

func parseScoreQuery(r *http.Request, name string, fallback float64) (float64, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 100 {
		return 0, fmt.Errorf("%s must be a number between 0 and 100", name)
	}
	return value, nil
}

func parseBoolQuery(r *http.Request, name string) (bool, error) {
	raw, present := r.URL.Query()[name]
	if !present {
		return false, nil
	}
	if len(raw) != 1 || (raw[0] != "true" && raw[0] != "false") {
		return false, fmt.Errorf("%s must be true or false", name)
	}
	return raw[0] == "true", nil
}

func parseAliasedOptionalBoolQuery(r *http.Request, primary, alias string) (*bool, error) {
	_, hasPrimary := r.URL.Query()[primary]
	_, hasAlias := r.URL.Query()[alias]
	if hasPrimary && hasAlias {
		return nil, fmt.Errorf("%s and %s cannot be combined", primary, alias)
	}
	name := primary
	if !hasPrimary {
		if !hasAlias {
			return nil, nil
		}
		name = alias
	}
	value, err := parseBoolQuery(r, name)
	if err != nil {
		return nil, err
	}
	return &value, nil
}

func parseAnnotationCategoriesQuery(r *http.Request, name string) ([]string, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return nil, nil
	}

	categories := make([]string, 0, 2)
	seen := make(map[string]bool, 2)
	for _, category := range strings.Split(raw, ",") {
		category = strings.TrimSpace(category)
		if category != "human" && category != "agent" {
			return nil, fmt.Errorf("%s must contain only human or agent", name)
		}
		if !seen[category] {
			seen[category] = true
			categories = append(categories, category)
		}
	}
	return categories, nil
}

func validateEnum(value, name string, allowed ...string) error {
	if value == "" {
		return nil
	}
	for _, candidate := range allowed {
		if value == candidate {
			return nil
		}
	}
	return fmt.Errorf("%s must be one of: %s", name, strings.Join(allowed, ", "))
}

func validateTimestampQuery(name, value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	return storage.ParseQueryTime(name, value)
}

// validateRangeQuery checks two bounds of the events a query reads: each is
// empty or a time that storage.ParseQueryTimeBound accepts, and from is not
// after to.
func validateRangeQuery(fromName, from, toName, to string) error {
	fromTime, err := validateTimeBoundQuery(fromName, from)
	if err != nil {
		return err
	}
	toTime, err := validateTimeBoundQuery(toName, to)
	if err != nil {
		return err
	}
	if !fromTime.IsZero() && !toTime.IsZero() && fromTime.After(toTime) {
		return fmt.Errorf("%s must be before or equal to %s", fromName, toName)
	}
	return nil
}

func validateTimeBoundQuery(name, value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	return storage.ParseQueryTimeBound(name, value)
}

func parseSelectionID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid selection ID")
	}
	return id, nil
}

func (h *APIHandler) requireEvent(w http.ResponseWriter, r *http.Request, eventID string) bool {
	if !apiEventIDPattern.MatchString(eventID) {
		writeError(w, http.StatusBadRequest, "invalid event ID")
		return false
	}
	exists, err := h.query.EventExistsContext(r.Context(), eventID)
	if err != nil {
		if requestCancelled(w, r) {
			return false
		}
		writeError(w, http.StatusInternalServerError, "failed to verify event ID")
		return false
	}
	if !exists {
		writeError(w, http.StatusNotFound, "event not found")
		return false
	}
	return true
}

func (h *APIHandler) requireSelection(w http.ResponseWriter, selectionID int64) bool {
	exists, err := h.annotations.SelectionExists(selectionID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to verify selection ID")
		return false
	}
	if !exists {
		writeError(w, http.StatusNotFound, "selection not found")
		return false
	}
	return true
}
