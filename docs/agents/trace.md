# Investigation trace

Every agent run records an investigation trace: an ordered list of what the
run did and concluded. An entry has a phase (`planning`, `querying`,
`analyzing`, `deciding`, `acting`, `checking`, `skipping`, `paused`,
`resumed`, `error`, `complete`), a kind (such as `plan`, `query`,
`retrieval`, `tool_result`, `analysis`, `decision`, `action`, `lifecycle`,
`error`), a summary, and, when they apply, details, the query, the decision,
the tool, the result count, the event and todo IDs, and metadata. It records
operational summaries and decisions, not the model's hidden reasoning.

The worker stores each entry in the case's `agent_status.sqlite` as the run
adds it, at its sequence number, which starts at 1. When the run ends, it
stores again the entries the engine still holds in memory (the newest 1,000),
and adds one `trace_entries_dropped` entry for each range of entries it could
not store while the run was active. Deleting a run deletes its trace.

## Reading it in the web UI

A run card's **Investigation Trace** panel (**Thinking Log** while the run is
active) shows the newest entries, newest first. **Open full trace** opens the
whole stored trace in a drawer, also while the run is active:

- Pages of 100 entries, oldest first, each with its sequence number, time in
  UTC, and every field in full. **First**, **Earlier**, **Later**, and
  **Latest** move between pages.
- **Phase**, **Kind**, and **Search the trace** narrow the entries; a search
  matches the summary, details, query, decision, tool, and event and todo IDs,
  ignoring the case of ASCII letters.
- **Export JSON** and **Export text** save every entry of the stored trace,
  whatever the filters show. The page reads the trace in pages of 5,000
  entries and builds the file itself: retention keeps a trace to a few such
  pages, and the paged route also serves the drawer, so the server needs no
  separate export route.

## Retention

A run keeps at most 20,000 stored entries. The largest run of the Windows
service test case stored 6,246 entries (about 1.2 MB of text) in 1,080 LLM
calls, close to six entries a call; at that rate a run at the highest
built-in limit, 2,700 LLM calls, writes about 15,700 entries, which stay
whole. Over the bound, each new entry removes one older entry:

1. the oldest retrieval step (phase `querying`: searches and context
   expansion, whose results the analyses and decisions that follow describe);
2. once none is left, the oldest entry of any kind.

Retention never removes the run's first 100 entries, which hold its plan and
first decisions, its newest 1,000 sequence numbers, nor a
`trace_entries_dropped` entry. The run counts the entries retention removed:
the run answers it as `trace_entries_trimmed`, its stored trace as
`trimmed_entries`, and the trace drawer and panel say so. Sequence numbers
are kept, so the gaps show where entries were removed.

The bound applies when a run writes its trace. A trace stored before this
version keeps all its entries until its run writes again; a version without
retention ignores the count and never trims.

## HTTP API

`GET /api/agents/runs/{id}/thinking` answers `entries` and `count`. Without
paging parameters it answers the newest `limit` entries (default 50): from
the live log of an active run, which has no `sequence`, or from the stored
trace. Each of these parameters reads the stored trace, also of an active
run:

| Parameter | Meaning |
|---|---|
| `after` | Entries after this sequence number, oldest first. `after=0` starts at the first entry. |
| `before` | Entries before this sequence number. Without `after`, the page holds the newest ones; a number larger than every sequence reads the newest page. |
| `phase`, `kind` | Only entries of these phases or kinds. Repeat the parameter or separate values with commas. |
| `q` | Only entries whose text contains this, at most 256 bytes; `%` and `_` match themselves. |
| `limit` | The page size, at most 5,000. A value that is not a positive number means 50. |

An answer from the stored trace also has `total`, the number of entries that
match the filters, `more_before` and `more_after`, which say whether matching
entries come before or after the page, and `trimmed_entries` when retention
removed some. To read a whole trace, start with `after=0` and repeat with
`after` set to the last `sequence` while `more_after` is `true`; to page back
from the newest entries, repeat with `before` set to the first `sequence`
while `more_before` is `true`. An `after` or `before` that is not a whole
number of 0 or more and a longer `q` answer `400`; an unknown run answers
`404`.
