package importer

// liveLineParser and fileLineParser parse each line of a live batch and of an
// imported file. They are parseLiveLine and importRun.parseLine; tests replace
// them to make the parse of a line panic.
var (
	liveLineParser = parseLiveLine
	fileLineParser = (*importRun).parseLine
)
