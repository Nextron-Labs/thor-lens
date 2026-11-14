package server

import (
	"encoding/json"
	"time"

	"github.com/NextronSystems/thor-lens/internal/config"
	"github.com/rs/zerolog/log"
)

// The web UI sends the timeline bounds of the UI config with every timeline
// query: timeline_min_date as min_date, and today plus timeline_future_days as
// max_date. A bound outside the storable range is refused (it used to fail the
// query), so a config with one breaks every list, count and histogram of the
// case.

// loadUIConfig reads the UI config of caseDir for the web UI, repaired by
// config.RepairUIConfig. A repair is logged; the file keeps the stored
// settings until the next save replaces them.
func loadUIConfig(caseDir string, now time.Time) config.UIConfig {
	stored := config.LoadUIConfig(caseDir)
	repaired := config.RepairUIConfig(stored, now)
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
