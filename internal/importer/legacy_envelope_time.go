package importer

import (
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

// envelopeTimestampSource is timeline.TimestampCandidate.Source of a time read
// from a record's timestamps map.
const envelopeTimestampSource = "timestamps"

// legacyEnvelopeSpecs names the object field of the envelope kinds that legacy
// audit records do not share with standardV3TimestampSpecs.
var legacyEnvelopeSpecs = map[string][]standardV3TimestampSpec{
	"autorun entry":  standardV3FileTimeSpecs([]string{"image"}, ""),
	"eventlog entry": {standardV3Timestamp("EVENT_TIME", "", "entry", "TimeCreated_SystemTime")},
	"prefetch info":  {standardV3TimestampArray("LAST_EXECUTION_TIME", "", "execution_times")},
}

// legacyEnvelopeTimes counts what correctLegacyEnvelopeTimes found.
type legacyEnvelopeTimes struct {
	// moved are the times that held the wall clock of their object field.
	moved int64
	// unchecked are the times no object field confirms: they keep their value.
	unchecked int64
}

// correctLegacyEnvelopeTimes puts the envelope times of a legacy audit record
// at the instant its object states. In some logs of hosts that are not on UTC,
// the envelope holds a time's local wall clock marked Z, truncated to the
// second, while the object states the same time with its real offset. Only the
// record can tell: a file holds times of several offsets (daylight saving time,
// zone history) and times that are UTC in the object as well, and other logs
// hold the right instant. So each time is compared with the one object field
// that holds it, and a time that field does not confirm keeps its value.
//
// A candidate keeps the field's zone, which lets isThorUnsetTime see the wall
// clock of a date that THOR decoded in local time.
func correctLegacyEnvelopeTimes(objectType string, object *types.Object, candidates []timeline.TimestampCandidate) legacyEnvelopeTimes {
	var times legacyEnvelopeTimes
	for index := range candidates {
		candidate := &candidates[index]
		if candidate.Source != envelopeTimestampSource {
			continue
		}
		stated := legacyEnvelopeFieldTimes(objectType, candidate.TimeKind, object)
		if value, ok := confirmedEnvelopeTime(candidate.Value, stated); ok {
			candidate.Value = value
		} else if value, ok := movedEnvelopeTime(candidate.Value, stated); ok {
			candidate.Value = value
			times.moved++
		} else {
			times.unchecked++
		}
	}
	return times
}

// legacyEnvelopeFieldTimes returns the times the object field of an envelope
// kind states with a UTC offset. A zone-less value states no instant.
func legacyEnvelopeFieldTimes(objectType, timeKind string, object *types.Object) []time.Time {
	for _, specs := range [][]standardV3TimestampSpec{standardV3TimestampSpecs[objectType], legacyEnvelopeSpecs[objectType]} {
		for _, spec := range specs {
			if spec.TimeKind != timeKind {
				continue
			}
			value, ok := standardV3ValueAtPath(interface{}(object.Fields()), spec.Path)
			if !ok {
				return nil
			}
			values := []interface{}{value}
			if spec.Multiple {
				values, _ = value.([]interface{})
			}
			var stated []time.Time
			for _, raw := range values {
				text, _ := raw.(string)
				if parsed, err := time.Parse(time.RFC3339, text); err == nil {
					stated = append(stated, parsed)
				}
			}
			return stated
		}
	}
	return nil
}

// confirmedEnvelopeTime returns envelope in the zone of the field that states
// the same instant, to the second.
func confirmedEnvelopeTime(envelope time.Time, stated []time.Time) (time.Time, bool) {
	for _, field := range stated {
		if envelope.Truncate(time.Second).Equal(field.Truncate(time.Second)) {
			return envelope.In(field.Location()), true
		}
	}
	return time.Time{}, false
}

// movedEnvelopeTime returns the instant of an envelope time marked as UTC that
// holds the wall clock of a field with another offset, to the second. An unset
// time is returned as the field states it: the unset FILETIME is only that with
// the fraction the envelope cut off.
func movedEnvelopeTime(envelope time.Time, stated []time.Time) (time.Time, bool) {
	if _, offset := envelope.Zone(); offset != 0 {
		return time.Time{}, false
	}
	for _, field := range stated {
		_, seconds := field.Zone()
		offset := time.Duration(seconds) * time.Second
		if offset == 0 || !envelope.Truncate(time.Second).Equal(field.Add(offset).Truncate(time.Second)) {
			continue
		}
		if isThorUnsetTime(field) {
			return field, true
		}
		return envelope.Add(-offset).In(field.Location()), true
	}
	return time.Time{}, false
}
