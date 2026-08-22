# Web interface

THOR Lens has four working areas: case setup, the Timeline explorer, the Case
review, and Agent Management. The header switches between the three
case-dependent views and its case-name menu closes the active case without
deleting it.

## Case setup

Starting `./thorlens serve` without `--case` opens the setup page. It can:

- import one JSONL, JSON, LOG, or Gzip-compressed THOR log;
- set the case name and timezone for zone-less log-line timestamps;
- show upload, processing, outcome, and diagnostic progress;
- open a valid case below the configured `--cases-dir`; and
- permanently remove an inactive saved case after confirmation.

Use the command-line importer for multi-file or whole-directory imports. Closing
an active case returns to setup and preserves its files. Removing a saved case
deletes its case directory and cannot be undone; see
[`../README.md`](../README.md#managing-cases) for the complete distinction.

## Timeline explorer

The Timeline combines a histogram, an evidence table, a filter panel, and a
detail inspector. On narrower screens, filters and details move into drawers
instead of using the desktop resizable columns.

### Filters

The evidence table supports:

- case-insensitive text search across object IDs, normalized titles and
  entities, raw object data, and source/reference paths;
- object-type and time-kind include/exclude filters;
- hostname filtering in multi-host cases;
- an inclusive minimum-score filter with `0+`, `30+`, `50+`, and `70+`
  shortcuts;
- separate analyst and AI filters for bookmarked, tagged, or commented events;
- tag matching with `OR` or `AND` logic; and
- saved entity/path exclusions.

Object Types, Time Kind, Hostnames, and Exclusions start collapsed. Counts are
loaded independently from the current event page, so a brief loading state is
normal when a case opens. The refresh button reloads evidence and annotations.

An active-filter summary appears above the table. Untimed evidence and extreme
timestamp outliers are called out separately so an investigator can include or
reveal them deliberately instead of silently losing them from a dated range.

### Histogram

The histogram always summarizes all dated evidence in the selected time range.
Search, type, score, hostname, tag, bookmark, comment, and exclusion filters
apply to the table below, not to the bars. This stable scope makes the chart a
case-level orientation aid while filters refine the review queue.

Bar height can show event volume or total score on a logarithmic scale; bar
color represents the highest score in that bucket. Hovering a bar shows its
time span, event count, and score details.

THOR Lens chooses a bar size from the visible width and range. The Bar size
selector can override it with an available minute, hour, day, week, month, or
year interval. Drag across the plot to select a range, click a bucket to zoom,
or use the preset range buttons. Back and forward controls traverse recent
selections, and **Clear selection** returns to the current case range. The
histogram height is also resizable.

### Evidence table and inspection

The table loads events incrementally and supports time-first or score-first
sorting. Columns are resizable. Selecting a row opens its detail view; a right
click opens actions for filtering, annotations, exclusions, and selections.
Selecting useful text also offers quick search/filter actions.

The inspector can follow resolvable references into another event while keeping
a bounded back stack. Use **Reveal in timeline** to reset incompatible filters,
select the inspected event in the table, and retain a reference-target search
when one was used.

Detail tabs are:

- **Overview**: normalized event fields and score;
- **Comments**: attributed analyst/AI comments, Markdown rendering, provenance,
  and new analyst comments;
- **Subject**: structured `raw_object` data;
- **Reasons**: detection reasons from `raw_reasons`;
- **Refs**: structured references and navigable targets from `raw_references`;
  hidden when no meaningful reference exists; and
- **Raw JSON**: the complete imported source record from `raw_record`, always
  last.

Analyst tags and bookmarks can be changed from the inspector. AI annotations
are visually distinct and keep their scenario/run provenance. Common annotation
and exclusion actions expose a short-lived Undo control.

## Case review

The Case view is a chronological review of annotated evidence rather than the
complete event stream. Filter it by annotation type (comments, tags, or
bookmarks) and by analyst/AI origin, then choose newest-first or oldest-first.

An analyst can remove an item from the active case review with a disposition
such as false positive, benign/expected, duplicate, or out of scope, optionally
adding a note. Dismissed items remain in the evidence store and can be reviewed
and restored from the **Dismissed** view. This is different from deleting a
saved case on the setup page.

The current active Case view can be exported as CSV or a printable HTML report.
Exports honor the selected annotation types, origins, and sort direction.

## Agent Management

Agent Management configures model providers, views and edits existing scenario
files, starts one or more scenario runs, and shows live status, investigation
steps, traces, statistics, and attributed annotations. Completed run
annotations can be rolled back without changing the immutable timeline.

See [agent configuration](agents/config.md) and
[agent scenarios](agents/scenarios.md) for setup and safety details.

## Keyboard shortcuts

Timeline shortcuts are disabled while focus is in an input or textarea and do
not intercept Command/Ctrl/Alt combinations.

| Key | Action |
|---|---|
| `j` or `Down` | Select the next event. |
| `k` or `Up` | Select the previous event. |
| `Enter` or `Right` | Open/show details for the selected event. |
| `Left` or `Esc` | Go back in reference inspection or close details. |
| `b` | Toggle the analyst bookmark. |
| `t` | Focus the tag input. |
| `/` | Focus evidence search. |
| `f` | Add the selected entity to exclusions. |
| `p` | Add its parent path to exclusions. |
| `d` | Clear the histogram selection. |
| `c` | Clear search. |

## Older imported cases

Cases whose Parquet schema predates `raw_record` remain usable, but their **Raw
JSON** tab shows a re-import notice. Re-import the original log with the current
THOR Lens version to preserve complete source records and current import
diagnostics.
