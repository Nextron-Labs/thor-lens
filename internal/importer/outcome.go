package importer

// OutcomeSummary translates the importer's internal accounting into the
// mutually exclusive outcome groups shown to CLI and web users.
type OutcomeSummary struct {
	ImportedNormally     int64 `json:"imported_normally"`
	ImportedWithWarnings int64 `json:"imported_with_warnings"`
	Unparsed             int64 `json:"unparsed"`
	Lost                 int64 `json:"lost"`
	NeedsReview          int64 `json:"needs_review"`
}

// CalculateOutcomeCounts derives user-facing outcome counts from an import
// result. Diagnostics attached to fallback records are not double-counted as
// records imported with warnings.
func CalculateOutcomeCounts(result *Result) OutcomeSummary {
	if result == nil {
		return OutcomeSummary{}
	}

	importedWithWarnings := result.Diagnostics - result.FallbackLines
	if importedWithWarnings < 0 {
		importedWithWarnings = 0
	}
	importedNormally := result.NormalizedLines - importedWithWarnings
	if importedNormally < 0 {
		importedNormally = 0
	}
	// Blank lines are not records, so skipping them loses nothing.
	lost := result.InputLines - result.BlankLines - result.NormalizedLines - result.FallbackLines
	if lost < 0 {
		lost = 0
	}

	return OutcomeSummary{
		ImportedNormally:     importedNormally,
		ImportedWithWarnings: importedWithWarnings,
		Unparsed:             result.FallbackLines,
		Lost:                 lost,
		NeedsReview:          result.Diagnostics,
	}
}
