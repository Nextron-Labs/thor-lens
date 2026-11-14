package config

import (
	"fmt"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// NoTimelineMaximum is the timeline_future_days of a config without a maximum
// date, which the Settings dialog saves after "Reset time window".
const NoTimelineMaximum = -1

// MaxTimelineFutureDays returns the most future days whose maximum date the
// timeline can apply. One day is left over for the browser, which adds the
// days in its own time zone and clock.
func MaxTimelineFutureDays(now time.Time) int {
	_, latest := timeline.StorableTimeRange()
	return int(latest.Sub(now)/(24*time.Hour)) - 1
}

// ValidateUIConfig checks a config before it is saved: timeline_min_date is
// empty or a time the timeline can apply, timeline_future_days is
// NoTimelineMaximum or keeps the maximum date applicable, and the minimum is
// not after the maximum.
func ValidateUIConfig(cfg UIConfig, now time.Time) error {
	now = now.UTC()
	var minDate time.Time
	if cfg.TimelineMinDate != "" {
		parsed, err := timeline.ParseQueryTimeBound("timeline_min_date", cfg.TimelineMinDate)
		if err != nil {
			return err
		}
		minDate = parsed
	}
	maxDays := MaxTimelineFutureDays(now)
	if cfg.TimelineFutureDays != NoTimelineMaximum && (cfg.TimelineFutureDays < 0 || cfg.TimelineFutureDays > maxDays) {
		return fmt.Errorf("timeline_future_days must be -1 (no maximum) or between 0 and %d", maxDays)
	}
	if cfg.TimelineMinDate != "" && cfg.TimelineFutureDays != NoTimelineMaximum {
		if maxDate := now.AddDate(0, 0, cfg.TimelineFutureDays); minDate.After(maxDate) {
			return fmt.Errorf("timeline_min_date must not be after the timeline maximum, today plus timeline_future_days (%s)",
				maxDate.Format(time.RFC3339))
		}
	}
	return nil
}

// RepairUIConfig replaces the settings of cfg that ValidateUIConfig refuses,
// which versions without that check saved: a minimum date outside the
// storable range moves to its nearer end, an unreadable one becomes the
// default, negative future days mean no maximum, too many become the most
// that MaxTimelineFutureDays allows, and a minimum after the maximum becomes
// the default.
func RepairUIConfig(cfg UIConfig, now time.Time) UIConfig {
	defaults := DefaultUIConfig()
	earliest, latest := timeline.StorableTimeRange()
	if cfg.TimelineMinDate != "" {
		parsed, err := timeline.ParseQueryTime("timeline_min_date", cfg.TimelineMinDate)
		switch {
		case err != nil:
			cfg.TimelineMinDate = defaults.TimelineMinDate
		case parsed.Before(earliest):
			cfg.TimelineMinDate = earliest.Format(time.RFC3339)
		case parsed.After(latest):
			cfg.TimelineMinDate = latest.Format(time.RFC3339)
		}
	}
	if cfg.TimelineFutureDays < 0 {
		cfg.TimelineFutureDays = NoTimelineMaximum
	} else if maxDays := MaxTimelineFutureDays(now); cfg.TimelineFutureDays > maxDays {
		cfg.TimelineFutureDays = maxDays
	}
	if ValidateUIConfig(cfg, now) != nil {
		cfg.TimelineMinDate = defaults.TimelineMinDate
	}
	return cfg
}

// TimelineWindow returns the date window the web UI applies to its default
// view for cfg at now: timeline_min_date, and now plus timeline_future_days to
// the second. Either is empty when cfg sets none. The UI adds the days in the
// browser's clock and time zone.
func (cfg UIConfig) TimelineWindow(now time.Time) (minDate, maxDate string) {
	if cfg.TimelineFutureDays >= 0 {
		maxDate = now.UTC().AddDate(0, 0, cfg.TimelineFutureDays).Format(time.RFC3339)
	}
	return cfg.TimelineMinDate, maxDate
}
