package importer

import (
	"fmt"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// maxRecordRows is the most timeline rows one record may have, one per time
// it names. Every row carries the whole raw record, so a record of a few
// megabytes that lists many thousands of times would otherwise expand into
// gigabytes, in a live batch into more than an Arrow string column holds.
// Real THOR logs stay far below it: the two standard logs of testdata and the
// Windows audit trail have at most 5 rows per record, a Linux audit trail 8
// (a systemd service with the file times of its unit and its image), and the
// largest fixed set of time fields of any object type is 18.
const maxRecordRows = 64

// diagnosticRowLimit marks a record that had more than maxRecordRows rows.
// The rows of its first maxRecordRows times, in time order, are kept.
const diagnosticRowLimit = "row_limit"

// limitRecordRows keeps the first maxRecordRows of events, the rows of one
// record in time order. A record over the limit gets a row_limit diagnostic
// that says how many rows it had and how many were dropped; a diagnostic it
// already had is kept in its message, as a record carries one.
func limitRecordRows(events []timeline.Event, diagnostic *lineDiagnostic) ([]timeline.Event, *lineDiagnostic) {
	if len(events) <= maxRecordRows {
		return events, diagnostic
	}
	message := fmt.Sprintf(
		"record has %d timeline rows, more than the %d one record may have; the rows of its first %d times are kept and %d are dropped, the raw record keeps every time",
		len(events), maxRecordRows, maxRecordRows, len(events)-maxRecordRows,
	)
	if diagnostic != nil {
		message += "; " + diagnostic.message
	}
	// A copy, so that the dropped rows are not kept alive with the line.
	kept := append([]timeline.Event(nil), events[:maxRecordRows]...)
	return kept, &lineDiagnostic{kind: diagnosticRowLimit, message: message}
}
