package server

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/NextronSystems/thor-lens/internal/config"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/rs/zerolog/log"
)

// The web UI sends the timeline bounds of the UI config with every timeline
// query: timeline_min_date as min_date, and today plus timeline_future_days as
// max_date. A bound outside the storable range is refused (it used to fail the
// query), so a config with one breaks every list, count and histogram of the
// case.

// noTimelineMaximum is the timeline_future_days of a config without a maximum
// date, which the Settings dialog saves after "Reset time window".
const noTimelineMaximum = -1

// maxTimelineFutureDays returns the most future days whose maximum date the
// timeline can apply. One day is left over for the browser, which adds the
// days in its own time zone and clock.
func maxTimelineFutureDays(now time.Time) int {
	_, latest := storage.StorableTimeRange()
	return int(latest.Sub(now)/(24*time.Hour)) - 1
}

// validateUIConfig checks a config before it is saved: timeline_min_date is
// empty or a time the timeline can apply, timeline_future_days is
// noTimelineMaximum or keeps the maximum date applicable, and the minimum is
// not after the maximum.
func validateUIConfig(cfg config.UIConfig, now time.Time) error {
	now = now.UTC()
	var minDate time.Time
	if cfg.TimelineMinDate != "" {
		parsed, err := storage.ParseQueryTimeBound("timeline_min_date", cfg.TimelineMinDate)
		if err != nil {
			return err
		}
		minDate = parsed
	}
	maxDays := maxTimelineFutureDays(now)
	if cfg.TimelineFutureDays != noTimelineMaximum && (cfg.TimelineFutureDays < 0 || cfg.TimelineFutureDays > maxDays) {
		return fmt.Errorf("timeline_future_days must be -1 (no maximum) or between 0 and %d", maxDays)
	}
	if cfg.TimelineMinDate != "" && cfg.TimelineFutureDays != noTimelineMaximum {
		if maxDate := now.AddDate(0, 0, cfg.TimelineFutureDays); minDate.After(maxDate) {
			return fmt.Errorf("timeline_min_date must not be after the timeline maximum, today plus timeline_future_days (%s)",
				maxDate.Format(time.RFC3339))
		}
	}
	return nil
}

// repairUIConfig replaces the settings of cfg that validateUIConfig refuses,
// which versions without that check saved: a minimum date outside the
// storable range moves to its nearer end, an unreadable one becomes the
// default, negative future days mean no maximum, too many become the most
// that maxTimelineFutureDays allows, and a minimum after the maximum becomes
// the default.
func repairUIConfig(cfg config.UIConfig, now time.Time) config.UIConfig {
	defaults := config.DefaultUIConfig()
	earliest, latest := storage.StorableTimeRange()
	if cfg.TimelineMinDate != "" {
		parsed, err := storage.ParseQueryTime("timeline_min_date", cfg.TimelineMinDate)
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
		cfg.TimelineFutureDays = noTimelineMaximum
	} else if maxDays := maxTimelineFutureDays(now); cfg.TimelineFutureDays > maxDays {
		cfg.TimelineFutureDays = maxDays
	}
	if validateUIConfig(cfg, now) != nil {
		cfg.TimelineMinDate = defaults.TimelineMinDate
	}
	return cfg
}

// loadUIConfig reads the UI config of caseDir for the web UI, repaired by
// repairUIConfig. A repair is logged; the file keeps the stored settings until
// the next save replaces them.
func loadUIConfig(caseDir string, now time.Time) config.UIConfig {
	stored := config.LoadUIConfig(caseDir)
	repaired := repairUIConfig(stored, now)
	if repaired != stored {
		log.Warn().Str("path", config.UIConfigPath(caseDir)).
			Str("stored_min_date", stored.TimelineMinDate).Int("stored_future_days", stored.TimelineFutureDays).
			Str("min_date", repaired.TimelineMinDate).Int("future_days", repaired.TimelineFutureDays).
			Msg("The UI config holds timeline bounds that the timeline cannot apply; using repaired bounds until the settings are saved")
	}
	return repaired
}

// saveUIConfig replaces the UI config of caseDir with writeFileAtomic, so that
// a failed write keeps the previous settings instead of a truncated file.
func saveUIConfig(caseDir string, cfg config.UIConfig) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(config.UIConfigPath(caseDir), data, 0o644)
}
