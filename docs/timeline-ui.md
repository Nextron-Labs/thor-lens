# Timeline Interface

The timeline view combines filters, a time histogram, an event table, and a
detail sidebar.

## Filters

The **Object Types**, **Time Kind**, and **Hostnames** groups start collapsed to
leave more room for the active filters and event list. Expand a group to select
individual values.

Object-type counts are loaded separately from the event page. A short loading
state is therefore normal when a case is first opened.

The evidence search covers normalized titles and entities, raw object data,
object identifiers, and source/reference paths. Searching for a source filename
such as `ad.trace` therefore also finds log-line events derived from that file.

## Histogram

The histogram adapts its bucket size to the selected time range and available
width. Use the bucket selector to override automatic sizing with minute, hour,
day, week, month, or year buckets when that choice is available.

Dragging across the histogram selects a time range. Clearing the selection
returns to the current filter range.

## Event details

Selecting an event opens the detail sidebar. Clearing the event selection also
closes the sidebar.

The available tabs are:

- **Overview**: normalized event fields and annotations
- **Comments**: human and agent comments
- **Subject**: the parsed subject/object stored in `raw_object`
- **Reasons**: detection reasons stored in `raw_reasons`
- **Refs**: references stored in `raw_references`; hidden when the event has no
  references
- **Raw JSON**: the complete imported JSONL record stored in `raw_record`

**Raw JSON** is always the last tab. The **Refs** tab is omitted for `null`,
empty arrays, empty objects, empty strings, and missing values so that the
remaining tabs fit more reliably on one line.

## Legacy cases

Cases imported before v0.3 do not have `raw_record`. The other detail tabs
remain available, but the **Raw JSON** tab displays a re-import notice.

Re-import the original audit log with v0.3 or newer to preserve complete source
records.
