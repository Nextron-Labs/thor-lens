# Web interface

THOR Lens separates the case launcher from the six views of an open case.
Without an open case, the launcher offers **Import logs**, **Open case** and
**Connect AI**, and in a service **Network receiver** as well: a workstation
works on imported files and has no receiver (see
[Two modes](serving.md#two-modes)). Once a case is open, the persistent
case header names the **Current case** and switches between **Timeline**,
**Case**, **System**, **Rules**, **Agents**, and **Operations** without
leaving or closing that case.
Its case-name menu has **Switch case…**, which lists the other stored cases,
the most recently opened first, and closes this case and opens the chosen one
in one step, and **Close case…**, which closes the case for the whole service
without deleting it. Both say what closing stops: MCP requests, AI workers, and
the analysis in other tabs.

The **Operations** view is the operator dashboard for the open case. It has
up to five sections, as tabs, and the address keeps the open one
(`&tab=connect`), so that a link leads straight to it:

| Section | What it holds |
|---------|---------------|
| **Overview** | Where to connect, first: the address THOR sends scans to and the MCP endpoint for AI clients, each with its status. Below them the case and source size, source records, timed timeline points, observed hosts and scans, and the free capacity of the volume containing the case. Fits on one screen. |
| **Live view** | The hosts that send scans, drawn around the service, each with the state of its link (`&tab=live`). Shown when the case holds receiver data. See [Live view](network-ingestion.md#live-view). |
| **Received scans** | The scans of the case. Shown when the case holds receiver data. |
| **Send scans** | The THOR sender command and the receiver's address and settings. Shown when the receiver writes to the open case. |
| **Connect AI** | How to connect Codex, Claude Code or another MCP client, with the access token; see [Connect AI](#connect-ai). |

Every section shows first what its reader needs to act, and keeps the rest
one click away. On the overview, the **Network receiver** card shows the
receiver address with its port, the transmission, who may connect, how much
arrived and when, and any receiver errors; the **MCP for AI clients** card
shows the endpoint, the transport, whether an access token is needed and the
number of tools. Either address can be copied. **Details** on a card opens its
figures: connections, records, data, last input and errors of the receiver;
the case binding, active MCP requests and running AI workers of MCP. The
storage volume shows its free capacity and opens the remaining figures the
same way.

A workstation's overview has the MCP card alone, because nothing sends a
workstation scans. The receiver card is there in a service, and for a case
that a service received and a workstation opens: it then shows what the
receiver recorded.

A receiver that listens on every interface of its system (`0.0.0.0`, as in
the container image) reports no address for senders unless
`--ingest-sender-address` names one. The card then shows the port with
`<THOR_LENS_HOST>` in the host's place and asks for the name or address under
which the source systems reach the service; THOR Lens does not guess it (see
[Network ingestion](network-ingestion.md)).

For file imports, the host total comes from THOR log metadata. Audit-trail
imports, whose envelope has no hostname field, show an inferred total only when
each source file contains one consistent `COMPUTERNAME` or `HOSTNAME` value;
otherwise the host total remains unknown rather than displaying a misleading
zero. Like the Timeline, Operations, Agents, and the receiver show times in UTC
and name the zone: `2026-08-24 12:33:17 UTC`.

When the open case is the network receiver's destination, **Received scans**
holds the receiver's controls, as the start page's **Network receiver** tab
does: the received case with its status, the scans with **Delete scan**, and
**Stop receiving and seal case**, which always asks for confirmation; **Send
scans** holds the sender instructions. When the receiver writes to another
case, the overview shows the receiver's status and says where its controls
are, and **Received scans** lists only the scans this case holds.

## Guided tours

The first time a browser shows a section of the interface, a short tour
explains what the section shows and where its main controls are. A tour is a
small explanation that stands beside one part of the section after the other,
with an outline around that part: a title, two or three sentences, the number
of the step (`2 of 6`), **Back** and **Next**.

| Tour | Starts | Its steps point at |
|------|--------|--------------------|
| **Start page** | On the start page | The tasks, the network receiver of a service, the area that takes a log, the mode, the status bar |
| **Timeline** | In the Timeline | The histogram, the filters, the evidence table, the bar of keyboard shortcuts |
| **Evidence details** | When the details of an event open, in the Timeline, the Case view, the System view or the Rules view | The **Related** row with **System** and **Investigate**, the tabs, the tag, bookmark and verdict controls |
| **Muted rules** | When a finding is shown for the first time, in the **Reasons** tab of the details | **Mute this rule** and **Rules view** on the finding, then **Muted rules** in the status bar |
| **Case** | In the Case view | The lanes, the lane's search and filters, the layout and **Export** |
| **System** | In the System view | The system, the trees and lists, the filter with **Min score**, the entries |
| **Rules** | In the Rules view | The list of rules, the chosen rule, what a mute would do, the tabs, the host |
| **Agents** | In Agents | The run lists and **Scenarios**, **Configure LLM**, **Start Agent** |
| **Operations** | In Operations | The sections, where to connect, the figures of the case |
| **Live view** | When the Live view of Operations opens | The hosts around the service, **Details** and **Names only**, the legend |

The first tour in a case starts with a step on the toolbar, which names the
six views and the case menu, and ends with a step on the status bar, which
names **Muted rules** and **Tour**. The tours after it leave these two steps
out.

A tour takes nothing away from the interface:

- Clicks reach what is behind the explanation, and the tour stays open while
  you use the view. It ends when you leave the view.
- **Skip tour**, the close button and `Esc` leave it at any step. A tour
  counts as seen as soon as it is shown, so it does not come back after that.
- **Skip all tours**, on the first step of a tour that started by itself,
  counts every tour as seen: no section shows one by itself any more.
- A step whose part is not on screen is left out, and the steps are counted
  without it: the network receiver on a workstation, the filters in a narrow
  window, where they are in a drawer, the shortcut bar on a touch screen. No
  step depends on the mode THOR Lens runs in.
- A tour does not start while a dialog or a menu is open, and an open tour
  steps aside while one is: it is back when the dialog or the menu closes.
  In a narrow window the evidence details are such a dialog, so their tour
  is shown in a window wide enough for the details column.
- The tour of a part that opens in a view (the evidence details, a finding
  in their **Reasons** tab, the Live view) does not follow directly on
  another tour: it starts the next time the part opens.
- A step points only at what its pane shows: of several findings, the first
  one that is not scrolled out of the **Reasons** tab.
- In a narrow window the explanation takes the window's width, at the edge
  its part leaves free.

**Tour**, at the right end of the status bar, shows the tour of the open view
again from its first step, whether it was seen or not. It includes the two
steps on the window, the step on **Muted rules** in the Timeline, the Case
view, the System view and the Rules view, and the steps of the evidence details, of a finding
or of the Live view while they are open.

From the keyboard: a tour that opens takes the focus to **Next**, unless the
focus is in a text field. `Right` and `Left` step forwards and back, `Enter`
presses the focused button, and `Esc` closes the tour wherever the focus is.
While a dialog or a menu is open, `Esc` closes that first. The keys pressed in
the explanation do not reach the shortcuts of the view behind it. When the
tour closes, the focus returns to where it was.

The browser remembers the tours it has shown (`thor-lens:tours-seen:v1` in its
local storage), for the address of this THOR Lens. The service keeps nothing
about them, since a workstation has no login: another browser, or a private
window, shows them again, and a new case does not. A browser that refuses
storage cannot remember a tour, so no tour starts by itself there; **Tour**
still shows one. When a later version changes a section so much that its tour
is worth seeing again, that one tour is shown once more.

The dialogs have no tour: the settings, **Investigate this event** and the
others say what they do in their first lines. The tours are
data in `web/src/tour/tours.ts`: a step names the place it points at, its
title and its text, and an element of the interface takes that place with
`tourAnchor('<place>')`.

## Case setup

Starting `./thorlens serve` without `--case` opens the start page. It imports
logs into a new case, opens and deletes saved cases, and connects AI clients;
in a service it shows the network receiver as well. For scripts and whole
directories, use the [command line](importing.md).

### Browser imports

The start page imports one or more THOR log files (`.jsonl`, `.json`, `.log`,
Gzip or Zstandard) into one case, atomically, so several hosts share one
timeline.

- **Selection.** Shows each file with its size; files can be added and
  removed. The case name is prefilled from the first file and keeps your
  edits. File names must be unique, and plain and compressed copies of one
  file cannot be selected together.
- **Advanced settings.** A log timezone for timestamps without an offset.
- **Checked first.** A taken or [invalid](importing.md#case-names) case name and an
  unknown timezone are refused before any file is sent.
- **While an upload runs**, opening or deleting a case and another import are
  refused at once. A full disk ends the upload with `not enough disk space in
  the cases directory to store the upload`.
- **Cancel upload** ends a transfer that is still running. The service deletes
  what it received; the files and settings stay selected.
- **Cancel import** works until the service starts to open the new case: no
  case is created, and the upload and the partial import are deleted. A cancel
  that arrives while the case is being created does not undo it; delete the
  case under **Open case**.
- **After a restart** the page says the service no longer knows the import and
  offers **Back to import**. The case exists only if the import finished
  before the restart.
- **Report.** Records imported normally, imported with warnings, unparsed,
  lost and to review, per file. Diagnostics show source file, line, error and
  a raw preview before the timeline opens.
- **A whole directory:** use `thorlens import --log-dir`.

### Managing cases

The start page lists the cases below `--cases-dir`: the most recently opened
first, then cases never opened, newest first.

- **Search and sort.** With two or more cases: a search by case name, host or
  source file, and **Sort by** last opened, name, creation time or records.
- **Card.** Records, hosts (when the metadata lists them), creation time, and
  last opened if recorded, in UTC. Long names are shortened on screen only.
- **Badge.** **No annotations** when nobody tagged, commented, bookmarked or
  assessed anything and no agent ran. Otherwise the number of annotations; the
  tooltip lists each count and the agent runs. No badge while another THOR
  Lens process has the case open.
- **System & scan details**, for a case with one known host. Expand it to see
  what THOR recorded when the scan started (its `Init` record): operating
  system, processor and memory, uptime, network addresses, THOR and signature
  versions, scan ID, limits and active modules. This reads the evidence
  without opening the case and never mixes two scans. Cases with several or
  unknown hosts have no such row; logs without startup information show an
  explanation.

| Action | Where | Result |
|---|---|---|
| Open | **Open** beside a saved case | Opens the case and its timeline. Refused while another THOR Lens process has it open |
| Switch | **Switch case…** in the case-name menu | Lists the other cases, most recently opened first (with a search above eight), and marks the receiver's case. **Switch** closes the current case, as **Close** does, and opens the other one. If the close fails, the current case stays open; if the open fails, **Open case** says why |
| Operations | **Operations** in the case header | Dashboard: case and volume capacity, receiver and scans, MCP binding, requests, workers. For a received case, the [Live view](network-ingestion.md#live-view) and each scan's [system and start details](network-ingestion.md#system-and-scan-details). The receiver's controls when the case is its destination |
| Close | **Close case…** in the case-name menu | Closes the case for the whole service, interrupts MCP requests and cancels built-in AI runs. Nothing is deleted, and the receiver keeps running. Opening a case restores MCP; automatic receiver binding resumes only after a restart |
| Delete | Trash button beside a saved case | A confirmation that names the case, repeats its facts with the time range of its events and counts its saved work. Then the case is deleted for good |

**Deleting cannot be undone.** It removes the case folder with:

- the timeline events, import metadata and diagnostics;
- tags, comments, bookmarks, selections and exclusion filters;
- AI assessments, evidence references and human dispositions;
- agent run history, traces, logs and status;
- for a case received over the network, its receive session with the raw
  records in `<cases-dir>/.incoming/<case>/`.

Rules of the delete dialog:

- An original log outside the case folder stays. Back up the case directory
  first if you need any of its data.
- With saved work, or when it cannot be counted, type the case name to
  confirm. The counts are read read-only, and not while another process has
  the case open.
- Refused while a case is open or an import runs: close the current case
  first. A case that changed meanwhile asks for a new confirmation.
- The case and its receive session are moved aside together first, so a
  failed deletion leaves neither half.
- Another THOR Lens process can share the cases directory. A case it has open,
  or whose receive session its receiver uses, is not deleted
  (`409 Conflict`, naming the other process).

**Operations keeps the case open.** Switching to **Operations** changes nothing
about MCP, AI runs or the current analysis. **Close case…** does: see the table
above.

**Incomplete network scans.** Open **Operations** and look at the **Received
scans** table of the receiver's case, or at **Scans in this case** for a case
received earlier. The row **Completion not observed**, or a reported error,
names the host, the scan ID, the time of the last record, the number of records
and THOR's latest error. The coverage banner inside a case is only a summary.
See [Network ingestion](network-ingestion.md#identify-an-incomplete-attempt).

### Connect AI

**Connect AI** is a tab of the start page and a section of **Operations**
while a case is open; the settings dialog shows it too. It starts with the MCP
endpoint, to copy, and one line that says how to reach it: the transport,
whether an access token is needed, and whether other systems can connect. Then
it leads through the setup in numbered steps:

1. **Put the access token into your terminal**, on a THOR Lens that asks for
   one. The setup command of step 2 names only the environment variable
   `THORLENS_AUTH_TOKEN`, from which the client reads the token each time it
   starts. The step shows the command that sets the variable, for macOS and
   Linux or for PowerShell, with `<access token>` in the token's place.
   **Show access token** loads the token into the command, which can then be
   copied, and shows the token alone for a client that takes it directly;
   **Hide access token** takes it out of the page again. The variable lasts as
   long as the terminal window, so the client starts in the same window; the
   step says how to keep it in the shell profile. The AI workers that run
   inside THOR Lens need none of this: the service hands them the token.
2. **Add THOR Lens to your client.** The Codex, Claude Code and **Other
   client** selectors produce a copy-ready setup command or configuration.
   Any client that speaks Streamable HTTP can connect.
3. **Check the connection** by asking the client which case is open. The
   step says what to do when the client reports that the variable is not set
   or THOR Lens refuses the request.

Below the steps, **Connection details and what a client can do** opens the
open case, case binding, transport, authentication and reachability, what an
assistant can do with the tools, and the current tool and resource counts.
Clients discover the current tool definitions after connecting; the operator
does not need to paste a static tool list into an agent prompt.

For an AI client on another machine, expand **Connect from another system**.
The panel generates either a one-time SSH tunnel command or a reusable
`~/.ssh/config` entry. Enter the SSH account, the hostname or IP of the system
running THOR Lens, and optionally a different local port if the suggested port
is occupied. The command and the entry can be copied once the account and host
are filled in; brackets around an IPv6 address are dropped, because `ssh` would
keep them as part of the host name. The resulting client-side MCP endpoint is
shown separately, with the setup command or configuration of the selected
client for that endpoint. When the browser refuses a copy, the panel says so;
select and copy the text manually.

THOR Lens uses the browser hostname as a suggestion only when the page was
opened through a non-loopback address. It does not guess a LAN address from
local interfaces because VPN, NAT, Docker, and multi-interface systems can make
that address unreachable. For the
[container image](serving.md#container-image), the Docker host and its
published port, rather than a container-internal address, are the SSH
destination. See the
[MCP remote-access guide](MCP.md#remote-access-through-ssh) for complete
commands and security notes.

## Timeline explorer

The Timeline combines a histogram, an evidence table, a filter panel, and a
detail inspector. From 1440 px wide, the inspector takes the full height beside
the other three; below that it starts under the histogram, which keeps the whole
width. On narrower screens, filters and details move into drawers
instead of using the desktop resizable columns. The details drawer keeps
keyboard focus inside it; `Esc` closes it unless focus is in a text field or an
open menu, or a referenced event is open: then `Esc` goes back first.

Below 768 px wide, as on a phone, the histogram's chart and its controls fold
away behind **Show chart**, so that the evidence table starts on the first
screen; the heading and the date-window status stay. The browser remembers
whether the chart was shown or hidden. Touch screens do not show the bar of
keyboard-shortcut hints, and they give the histogram's controls at least 24 px
each way.

Switching to another view and back keeps the Timeline as it was left: the
loaded rows and their scroll position, the expanded filter sections, the
histogram, and the selected event (opening the Case view closes its details).
Unsent comment and tag text stays with the event it was typed for, together
with the tab its details were on, across view switches, other rows and closed
details, until it is sent; leaving or reloading the page with unsent text, or
while files upload, asks first, and **Close case…** and **Switch case…** say
how many events' text they discard. The Timeline queries again only when its
filters changed meanwhile (a pivot
from the Case view, for example) or new data arrived in a live case; the tag
counts and the open details refresh. Annotations changed meanwhile (Case view
decisions, the details, agent runs reported in Agents, clearing tags, and any
change of the tag counts) reload the loaded rows in place, keeping their number
and scroll position. Only comments and bookmarks written outside this page, by
an MCP client or an agent run while Agents is not open, wait for the refresh
button.

The page's address holds the open case, the view, the event whose details are
shown, the System view's section and system (`&section=files&system=…`), the Rules view's rule and host (`&rule_kind=Sigma%20Rule&rule=…&rule_host=…`), the Case view's lane, the section of Operations, and the Timeline's
filters: the search text, the
minimum score, the time range and **Show full case**, object types, hosts, tags,
time kinds and bases, record roles, annotation authors and scan states, for
example `/?case=host-a&view=timeline&event=<event ID>&q=svchost&host=WS-01`. A
reload shows them again, and a copied link opens them in another tab or browser
of the same THOR Lens service. A view change, a selected event and a pivot add
a browser history entry, so **Back** and **Forward** step through them; typed
search text, other filter changes, a lane change and `j` or `k` replace the
current entry, so that Back does not step through every keystroke or row. The
address does not hold the table's order (the browser keeps it per case), the
histogram's mode and bar size, column widths, references opened from the
details, the Case view's type, author and run filters, or unsent text. A
parameter THOR Lens does not know, or a value it cannot use, keeps its default.
The address without any of these (`/`) shows the open case on a workstation.
On a service it shows the start page, which names the open case and opens it
with **Return to active analysis**; the page does not leave for that case by
itself, while a case that opens later, such as the receiver's after its first
records, still opens in the tab.
A link never opens its case by itself, since that would close the open case for
every tab, MCP client and AI worker: the open case, or the start page when none
is open, says which case the link is for, and the link's view appears once
that case is opened in the same tab. The browser tab's title names the shown
event, the view and the case.

The service has one open case for all tabs. When another tab or window closes
it or opens another case, this tab says so where it lands, in the case that is
open now or on the start page: which case was closed and which one is open.
The closed case's unsent comment and tag text, and its address, stay in this
tab and return when that case is opened here again. The tab notices within 5
seconds, when it gets focus, or at once when the service refuses one of its
requests because the case changed.

### Filters

The evidence table supports:

- case-insensitive text search across object IDs, normalized titles and
  entities, raw object data, detection reasons, and source/reference paths.
  A rule name, an indicator's title or a matched string finds the events it
  is a reason of. A complete event ID finds that event, and a complete scan
  ID the events of that scan. Type a path as it reads, `C:\Windows\cmd.exe`:
  the raw data also matches it with the backslashes JSON doubles;
- object-type, time-kind, and timestamp-basis include/exclude filters;
- separate filters for assessment evidence and scan activity;
- counted hostname filtering in multi-host cases;
- an inclusive minimum-score filter with a shortcut at the start of each
  score band (`0+`, `21+`, `40+`, `60+`, and `81+`);
- separate analyst and AI filters for bookmarked, tagged, or commented events;
- tag matching with `OR` or `AND` logic; and
- saved entity/path exclusions.

Object Types, Time Kind, Timeline meaning, and Exclusions start collapsed.
Timeline meaning appears only when semantic timestamp metadata is available,
and Hosts appears, expanded, only for multi-host cases. Counts are loaded
independently from the current evidence page, so a brief loading state is
normal when a case opens. The refresh button reloads evidence and annotations.

Tags starts expanded, and the browser keeps whether you closed it. Its list
scrolls after about a dozen tags, so Exclusions stays close below it. **Search
tags** narrows the list and ignores case, blanks, hyphens, and underscores, so
`cobalt strike` finds `cobalt-strike` and `cobaltstrike`; selected tags stay
listed. A person icon marks a tag that an analyst added and a robot icon one
that AI added; a tag both added shows both. When the tags come from more than
one origin, **All**, **Human**, and **AI** narrow the list to the tags that
origin added. Neither the search nor the origin choice filters the evidence:
selecting a tag finds every event that carries it, whoever added it, while
**Show Only**'s **Tagged** finds the events that an analyst or AI tagged with
any tag. AI agents store each tag in one
[canonical form](MCP.md#canonical-tags), such as `cobalt-strike` for
`CobaltStrike`; tags an analyst types keep their spelling.

**Merge tags…** below the tag list folds spellings of one finding into one
tag, such as the variants that cases tagged before the canonical forms keep,
or renames a tag. The dialog starts with the Tags search and lists each tag
with its events and whether a human, AI, or both added it. Choose the tags and
type the name they get under **Merge into**, which starts as the chosen tag on
the most events; the summary names the human and AI tags the merge changes.
Every event with a chosen tag then has that name instead, and an event that
already had it keeps one. A human tag stays a human tag, and an AI tag stays
with its run, so undoing the run still removes it. A tag filter on a merged
tag moves to the new name. The notice's **Undo** reverts the whole merge,
including the tags that folded into a name the event already had; it is
refused once a merged tag was removed or a merged tag's run was undone
meanwhile. `case:not-relevant` cannot be merged.

Selecting a counted value lists the events counted for it, and excluding it
lists the rest. Object Types ignores case and the blanks around a type, so it
lists each type once, under its most common spelling. Hosts lists every
hostname as stored, blanks around it included, and filters by that spelling.

The Time Kind facet counts rows by their stored kind and names each kind by a
label, such as **Image accessed** for `IMAGE_ACCESSED`; the stored value shows on
hover, and the filter chip and the inspector use the same label. THOR stores a
scheduled task's last run as `LASTRUN` or `LAST_RUN`, depending on where it read
the task: the facet lists both as one **Last run** entry with one count, and
selecting it filters on both. **Untimed** (`UNTIMED`) rows have no usable
timestamp, and **Out-of-range timestamp** (`INVALID_OUT_OF_RANGE`) rows have one
that cannot be stored. Neither has a timeline time.

The scope bar above the table shows one count, the **table results**, and the
active filters. Its information button opens the breakdown, and its other buttons
open direct views for assessments, detection-bearing assessments, rows without
timeline time, and scan messages; their tooltips name their counts.

Each active filter is a chip with its own × control, which clears that filter
alone, as the filters panel would. The range chip's × clears the selected range
like **Clear Selection**, so **Back to previous selection** restores it.
Removing the record role also removes the detection-bearing scope, which needs
the assessment role. Saved exclusions have no ×: remove them in the panel's
**Exclusions** section. While exclusions are saved, the scope bar also shows
how many rows they hide together over the whole case, such as **18 rows hidden
by exclusions**; its tooltip names the total and the highest hidden score, and
selecting it opens the **Exclusions** section. **Reset table filters** still
clears every filter except the exclusions. The range chip shows dates alone
when the range covers whole UTC days, from 00:00 to 23:59:59. Any other range also shows its times in
UTC, for example `2026-08-03 18:34 → 19:34 UTC` for a one-hour pivot.

| In the breakdown | What it counts |
|---|---|
| **Table results** | The rows the current filters list: **On the timeline** plus **Without timeline time**. |
| **On the timeline** | The listed rows with a timeline time, inside the configured date window or the selected range. |
| **Without timeline time** | The listed rows of time kind `UNTIMED` or `INVALID_OUT_OF_RANGE`, scan messages included. |
| **Source records** | The imported records. One record expands to one row per timestamp. |
| **Rows** | All rows of the case: **Timeline points**, **No timeline time**, and **Scan messages**. |
| **Timeline points** | The rows of the case with a timeline time, also those outside the date window. |
| **No timeline time** | The rows of the case without a timeline time, except scan messages: `UNTIMED` and `INVALID_OUT_OF_RANGE` rows, such as assessments without a suitable timestamp and unparsed records. |
| **Scan messages** | THOR messages that have only a scan time. Their time kind is `UNTIMED`. |

So on a case without scan messages, the `UNTIMED` count of the Time Kind facet
and **No timeline time** differ by the `INVALID_OUT_OF_RANGE` rows. The table
leaves those rows out until **No timeline time** or **Show full case** asks for
them: their stored time means nothing, so no date window can hold them. With
record roles, **No timeline time** on the scope bar lists the assessments among
these rows. Assessment timestamp coverage and the detection-bearing records are in
the breakdown as well.

Extreme timestamp outliers are called out separately on the histogram so an
investigator can reveal them deliberately instead of silently losing them from
a dated range.

### Histogram

The histogram summarizes timeline-eligible evidence in the selected time range
and reflects the active search, type, timestamp, record-role, score, hostname,
tag, bookmark, comment, and exclusion filters. Assessments without timeline time and scan
activity stay searchable in the table but never receive a synthetic position
in the histogram.

When those filters narrow the scope, all timeline points on the axis remain
visible as a muted baseline and the selected evidence is drawn above it. The
header and bucket tooltips show selected versus total timeline points. Cases with up to
four hosts show all host contributions by default. In larger cases, **Host
breakdown** lets the investigator highlight up to four hosts while all
remaining hosts are grouped as **Other**.

Bar height can show timeline-point volume or total score on a logarithmic
scale, and the bar body color represents the highest score in that bucket. In
the event-volume view, a proportional strip at the foot of each bar shows the
share contributed by the selected hosts and **Other** without changing the bar
height or score color. The strip is not shown in total-score mode because the
bucket API does not expose per-host score sums. Tooltips provide exact host
counts and percentages, rank the five largest host contributions, and summarize
the remainder instead of relying on color alone.

Scores have the same color in every view, in the bands of the histogram
legend: up to 20 no score (gray), then Info 21–39, Notice 40–59, Warning
60–80, and Alert 81 or more, in the colors of THOR's levels: green for Info,
blue for Notice, amber for Warning, and red for Alert. Their shades are chosen
so that the bands stay apart for color-blind readers too; the green and the
amber, which fall together without red-green vision, differ in lightness. A
filled score badge glows in its color, and a bar of the histogram has its
color in full unless a selection dims it. Notice, Warning, and
Alert start where THOR's levels of the same name start; THOR writes Info for
every score below 40, including 1 to 20. Score badges have black text. The score card of
the **Overview** tab names the band, and the **Level** column of a standard
log shows THOR's level in the color of its band. THOR writes an Alert only when
one reason scores at least 80, so a record that weaker reasons score above 80
is a Warning in the Level column and in the Alert band. The **Min score**
shortcuts are the band starts; the slider moves one point at a time, and any
other minimum works as before. The host strip and its legend use plum, pale
lavender, steel teal, and olive, with a light gray for **Other**: each sits
between two score colors and none comes near one. A host keeps its color when
another host joins the breakdown.

Object types use no amber, red, or pink, so none looks like a high score; a
type may be green or blue, as Info and Notice are, in its own column. Outside
the timeline, in **Operations**, the receiver panels, the
seal and scan deletion dialogs, and the case summary, a host's swatch comes from
its name: the comparison color the host prefers in the timeline, or a deeper or
lighter shade of it (pale pink, mauve, pale aqua, or khaki), so the host
has the same swatch in each of these views. The **Type** column, the bucket
tooltip, and the Case view's item icons give each object type its own color from
green through blue to violet, with black text on the Type badge: green for
execution evidence such as processes, AmCache, and the shim cache, blue for the
registry, and violet for persistence such as services, scheduled tasks, and
autoruns. Log lines and types without a color of their own are gray. When THOR's
stored level names another band than the score, the **Overview** score card adds
it, for example `THOR level: Warning` on an Alert card for a record that weaker
reasons score 81 to 90; when the two agree, the card shows only the band.

THOR Lens chooses a bar size from the visible width and range. The Bar size
selector can override it with an available minute, hour, day, week, month, or
year interval. Drag across the plot to select a range, click a bucket to zoom,
or use the preset range buttons, which select whole UTC days ending on the day
of the latest observed evidence in the configured date window. Scheduled times
such as `NEXTRUN` are not observed activity, so a future run does not move the
presets; each button's tooltip names the day. Back and forward controls traverse recent
selections, and a step over a [pivot](#pivots) also restores or reapplies its
filters and order. **Clear Selection**, a double-click on the plot, and `d` remove the
selected range: the histogram returns to the configured date window or, once
the whole case range was shown with **Show full case**, to the whole case range.
**Case range** always shows the configured date window, and **Show full case**
is the one control that adds the outliers outside it. With the keyboard, `Tab` reaches the bars, and the arrow keys,
`Home`, and `End` move between them. With `Shift`, they mark the bars from the
one where the marking started to the focused one, and the marked range shows
under the axis. `Enter` or `Space` zooms into the marked bars or, when none are
marked, the focused bar. `Esc` unmarks the bars or, when none are marked,
clears the selection. A move without `Shift`, leaving the bars, or a drag
unmarks them. The histogram height is also resizable.

Without a selected range, the axis fits the result: the case's timeline points
or, with filters, the points that match them. A few files with old or future
timestamps would otherwise leave the evidence a sliver at the edge of the chart.
The histogram first loads the configured date window, finds the shortest stretch
that holds at least 95% of the result, and then loads finer bars for that
stretch. If that stretch is more than half as long as the one from the first
matching point to the last, the axis keeps every point instead. **Fitted axis**
in the header says so and its tooltip names the stretch and how many points it
holds; with filters, the header counts them too (`336 of 350 selected`). The
table still lists every point. **Case range** draws the whole configured date
window until **Fit axis to evidence** fits the axis again. A case that is still
receiving data keeps the whole window, because its result keeps growing.

The automatic bar size fits the range the bars can cover. Without a selected or a
fitted range, that is the case's timeline evidence inside the configured date
window, so a case with three days of evidence opens with hour or day bars rather
than one month bar for the whole window. A selected range is used as it is. The
histogram loads once the case's metadata is known. When no evidence lies inside
the window, the window sets the bar size.

Each bar keeps its place in time: buckets without timeline points between the
first and the last bar are drawn as empty slots, and so are those from the
start to the end of a selected range. A long quiet stretch is visible as such,
and a drag selects exactly the slots it covers. If the slots would not fit the
chart's width, which can happen only when no bar size fits the range, the
histogram shows just the buckets with timeline points, side by side.

The labels under the chart name the first, the middle, and the last bar. The
first label starts at the left edge of the first bar, the last ends at the right
edge of the last bar, and the middle label sits under its bar. When there are
only a few bars, the labels sit just outside them. While you drag a selection,
or while a selection differs from the visible range, its start, length, and end
are shown over the middle of the labels.

### Evidence table and inspection

The table loads evidence incrementally and supports timeline-time,
observation-time, or score sorting. A case opens on **Score · highest first**,
because the newest timeline times are often future scheduled runs without a score.
The order an investigator chooses is remembered for that case and wins from then
on. Columns are resizable; Host is enabled by
default for multi-host cases, and Level and Module are recommended for standard
THOR logs. A host name too long for its column shortens the words it shares
with another host of the case first, so that the part that tells them apart
stays visible (`wi…19-col-1`); its tooltip names it in full. Time basis, record role, observation time, and source file/line are
available explicitly. Selecting a row opens its detail view. A right click on
a row, on the details, or on a Case card opens the event menu, and so do the
context-menu key and `Shift+F10` on a focused row. In order, it offers
**Bookmark** (**Remove bookmark** once the analyst bookmarked the event) and
**Tag…**; the **Show related events** pivots; **Copy event ID** and **Copy
entity**; and **Exclude entity** and **Exclude path**. Bookmark, Tag…, and the
exclusions do what `b`, `t`, `Shift+F`, and `Shift+P` do, shown beside them, but to the
event the menu opened on, which need not be the selected one: the selection and
the details stay, and the notice's **Undo** reverts that event's change. Only
**Tag…** selects the event, to open its details with the tag field focused.
While the menu is open, those four keys act on its event, the arrow keys move
through it, and `Esc` closes it and returns the focus. On a touch screen the
menu opens where the browser turns a long press into a right click (Chrome on
Android does; Safari on iOS does not). Selecting text in the evidence opens a
small menu with **Search for this**, **Copy string** and **Add to exclusion
filters**. `Command/Ctrl+C` on a focused row copies
its visible cells, separated by tabs, unless text is selected. Selecting useful
text also offers **Search for this** and **Copy string**, and below them
**Add to exclusion filters** and, for a path, **Add parent path to exclusions**.

The table renders only the rows near its viewport, and the selected row
wherever it is, so that a long list scrolls and resizes its columns as quickly
as a short one. It keeps at most 2,000 loaded rows, the most one request
returns, so that a live refresh reloads them in one request: scrolling on
drops the rows furthest back, and scrolling back loads them again. The
selection, `j` and `k`, the event menu, row copy, and the scroll position kept
across views work wherever the rows are.

**Timeline Time (UTC)** and **Observed (UTC)** are wide enough by default for a
timestamp with its seconds. A value that does not fit its column ends in an
ellipsis, and its tooltip names it in full (a time with its fraction of a
second, a type, a time kind). A row with keyboard focus, from `Tab`, `j`, or
`k`, wraps its cells instead, so that it shows these values, every tag, and why
a **Live** row is marked without a pointer; a clicked row stays on one line.
The **Columns** menu repeats the descriptions that the time columns' headers
show on hover. Each column's resize handle is a 24 px target on the column's
edge, and the arrow keys resize a focused one. Column widths saved by an
earlier version are kept, except the earlier defaults of the time columns,
which become the wider ones.

A saved exclusion hides every row whose entity, title, or raw record contains
its text, ignoring case, in every view, every browser tab, later sessions, and
the AI runs. So `Shift+F`, `Shift+P`, the event menu's exclusions, and the
selection menu's exclusion actions all ask first: **Save exclusion filter?**
shows the text and counts the rows it would hide, as in **Hide 18 of 1,865,482
rows (highest score 92, Alert) in every view, every tab, later sessions and AI
runs?**, also when it hides none. The count covers the whole case, regardless
of the other filters. The focus starts on **Cancel**, so `Enter` or `Space`
right after the shortcut saves nothing; **Cancel**, `Esc`, or a click outside
the dialog saves nothing. The confirm button names the rows it hides and is red
when the highest hidden score is in the Warning band or above.

The **Exclusions** section says under each pattern who saved it and when:
**Added by analyst · web · …** for one saved in the web UI, **Added by agent ·
claude-code · run 3f2a9c1b · …** for one an MCP client or an AI run saved
(**client not named** when the client gave no name; the run only when it gave
one), and **Origin not recorded · …** for one saved before THOR Lens recorded
it, which counts as the analyst's. An agent's exclusion has a blue edge and the
robot, as AI annotations do; the settings' exclusion list shows the same line.
Exclusions saved in another tab or by an MCP client appear within 5 seconds:
the tab already asks the server for its state every 5 seconds, and that answer
names the version of the saved set, so a change loads the exclusions again and
reruns the event list, histogram, and counts without an extra request.
**Refresh** also loads them again. Undoing an AI run removes the exclusions it
saved. Entity and path exclusions match the same way, entity, title, and raw
record alike; the two actions differ only in the text they start from.

The inspector can follow resolvable references into another event while keeping
a bounded back stack. Use **Reveal in timeline** to reset incompatible filters,
select the inspected event in the table, and retain a reference-target search
when one was used. An unsent comment or tag stays with the event it was typed
for: a referenced event starts with its own fields, and **Back** restores the
text. Closing the details or selecting another table row discards unsent text.
A save belongs to its event as well: while it runs, only that event's **Add**
buttons wait, and if it fails, the error shows on that event, also after
**Back**, until its text changes.

Detail tabs wrap onto further rows, so all of them stay on screen, and are:

- **Overview**: the leading AI verdict with its confidence and summary (every
  conclusion of a tie), the score, the event's tags, the subject's key fields
  (command line, parent, user, path, and strongest hash), then normalized
  evidence fields, timeline time and basis, observation time, module/scan
  identity, and source provenance. An entity that a key field already shows is
  not repeated. A process also shows its [process tree](#process-tree) and
  its [process details](#process-details) after the key fields;
- **Assessments**: the event's structured AI assessments as consensus cards
  (see [Case review](#case-review)); hidden when the event has none;
- **Comments**: attributed analyst/AI comments, Markdown rendering, provenance,
  and new analyst comments. A Markdown image is not loaded: it shows as
  `[image: <alt text>]`, with its address on hover. The trash button on an
  analyst comment, or on an AI comment that no run wrote, deletes it from
  every view, count and export, with an Undo notice; a failed deletion shows
  its reason below the comment box. An AI run's comment has no such button:
  undoing the run's changes on the Agents page withdraws it;
- **Subject**: structured `raw_object` data;
- **Reasons**: detection reasons from `raw_reasons`;
- **Refs**: structured references and navigable targets from `raw_references`;
  hidden when no meaningful reference exists; and
- **Raw JSON**: the complete imported source record from `raw_record`, always
  last.

A web address in the evidence is shown as text with a copy button, which says
**Copied** when it has copied it; only the references of a detection's
signature on **Reasons** are links, which open in a new tab.

Only the shown tab is drawn: a large subject or record is laid out only when
its tab is opened. Sections expanded inside a tab collapse again once another
tab was shown; unsent comment and tag text stays.

If a tab cannot be drawn, for example because of an unexpected value in the
record, it shows **Could not render this view** with the error message and, when
there is one, the same plain text the **Copy** button copies. The other tabs and
the annotation controls keep working. If the page itself fails to draw, THOR Lens
shows **Something went wrong** with the error message and a **Reload** button
instead of a blank page.

Analyst tags and bookmarks can be changed from the inspector: its bottom row adds
a typed tag or one of the **Quick tags** and toggles the bookmark, and **Overview**
lists the event's tags, where an analyst tag can be removed. The row's
**Verdict** menu gives the event a human verdict in the case, as the Case view's
cards do (see [Case review](#case-review)); its button names the current one.
Verdicts are no longer quick tags: `suspicious`, `benign`, and `false-positive`
tags already on events stay as they are. Below 30rem the **Quick tags** and
**Verdict** buttons show only their icons. AI annotations are
visually distinct and keep their scenario/run provenance. Common annotation and
exclusion actions expose a short-lived Undo control. Adding a tag or an
exclusion that already exists changes nothing and offers no Undo, so Undo never
removes the tag or exclusion that was there before. A write the server rejects
says why: tag and comment text stays in its box with the reason below it, and a
bookmark, an exclusion, clearing the human tags or an Undo that fails shows the
reason at the bottom of the page until it is dismissed.

### Process tree

The **Overview** of a process shows the **Process tree** of the scan that
logged it: the processes that started it, from the oldest ancestor down, the
process itself, the processes it started, and a line such as **1 other process
started by cmd.exe** that opens the processes its parent started beside it.
Each row names the process, its PID, its score when it has one, and its owner;
the command line is the row's tooltip. A row opens that process in the
details, with **Back to** leading to the process it was opened from, and **Open
full tree** shows every process of the scan in the [System](#system) view, at
this process.

The tree is the list of processes that ran when THOR scanned, not a history of
process starts: a process that had exited is not in it, and `process start`
records have no PID to place them. It is built from each process's PID, its
parent's PID and the `tree` field in which THOR lists the images of its
ancestors:

- A parent that THOR names but did not log as a process of its own is marked
  **not logged**. Its PID, image and command line come from what the child
  recorded about it, and it has no event to open. When exactly one logged
  process has the ancestors that THOR lists above it, the tree places it under
  that process; its tooltip says that no PID links the two.
- A PID alone does not make a parent. Windows may give the PID of a parent that
  exited to another process; THOR's `tree` field does not list that process as
  an ancestor, and the tree follows THOR.
- In a case with several hosts or scans, the tree holds the processes of the
  event's own scan. Saved exclusion filters and the date window do not apply to
  it.

THOR 11 writes the processes with these fields to an audit trail and to a
standard JSON log.

### Process details

Below the tree, **Process details** shows what THOR recorded about the process
itself:

- its logon session, the product named in its image, and whether the image
  carries an embedded signature and whose. Windows signs many of its own files
  in a catalogue instead; THOR reports those as having no embedded signature;
- the number of its threads, sockets and handles. **None logged** means that
  THOR wrote an empty list: a process without a listening port or connection,
  or a log in which THOR listed no handles;
- **Memory**: what PE-Sieve reported, such as *13 implanted*, with what it
  could not examine in brackets, or that the process has no PE-Sieve report;
- **Network**: every socket, the listening ones first, with its state, its
  local address and port, and the peer of a connection;
- **Handles**: the name and type of every handle THOR listed;
- **Memory ranges with matches**: the address, size and rights of the memory
  ranges THOR kept bytes of, and the file mapped there;
- **Image in file tree**, in the block's heading: the System view's file tree
  at the image of the process, with the files beside it;
- **Its image elsewhere in this scan**: the other objects of the same scan
  whose entity is the path of the process's image, by type: its file, its MFT
  and USN entries, earlier starts (`process start`), a Windows service or an
  AmCache entry. A row opens the object with the highest score of its type,
  and **Show in Timeline** searches the Timeline for the path. A scheduled
  task or a firewall rule names its program inside a longer text and is not
  listed here; the Timeline search finds it.

A list holds at most 500 entries and says so when it was cut.

## Muted rules

Some rules only make noise in a case: a Sigma rule that matches thousands of
ordinary files of one system, or a heuristic that every process of it trips.
They fill the views with scores that mean nothing there and hide the
findings that do. Such a rule can be **muted** for the case.

A muted rule stays on every event that carries it, and no row disappears.
Its score no longer counts:

- An event whose only reason is muted has no score. It keeps its row in the
  Timeline and its place in the process tree, the file tree and the lists.
- An event with other reasons keeps the score they give, by THOR's rule for
  several reasons: the highest counts in full, each further one with half
  the weight of the one before. So 77 from a YARA rule with 70 and a muted
  Sigma rule with 50 becomes 70.
- The details of such an event show **THOR 77** beside its score, and the
  **Reasons** tab shows the muted finding greyed, with its score struck
  through.

This holds wherever a score is shown or used: the Timeline with its
histogram, minimum score and score order, the Case view and its export, the
System view, and what MCP clients and AI agents read. The **Level** column
keeps the level THOR logged.

A rule is its kind, such as "Sigma Rule" or "YARA Rule", with its name. A
reason without a rule, such as an internal heuristic of THOR, is named by
its summary, for example "PE-Sieve found process with implanted section".

**To mute a rule**, open an event that carries it and choose **Mute this
rule** on the finding in the **Reasons** tab; **Unmute** there lets it count
again. In a case of several hosts, **Mute this rule** asks where: **In the
whole case** or **Only on** the event's host. A rule muted on one host keeps
its score on the others. The [Rules](#rules) view says before a mute what it
would do, and **Rules view** on the finding opens it at that rule.

**Muted rules** in the status bar at the bottom of the window, under the same
icon as **Mute this rule**, says how many rules are muted. The item is there
in every view of a case, also while no rule is muted (**Muted rules: none**).
A click opens the [Rules](#rules) view with **Muted only** on and the first
muted rule chosen; **Muted rules** in the **Reasons** tab does the same. There
each muted rule shows where it is muted and has **Unmute**, and **Apply the
muted rules** in the bar above the list, switched off, shows THOR's own scores
in every view again while the list is kept.

The list belongs to the case and is kept with its annotations. The views of
this window read their scores again after a change; another window shows the
new scores with its next query, for example after **Refresh** in the
Timeline.

In an audit trail THOR Lens derives the score of an event from its reasons,
so the score without a muted rule is exactly what the rest gives. A standard
log holds THOR's own total and does not list every reason of an event; there
an event whose listed reasons do not explain its score keeps it until every
one of them is muted.

Muted rules differ from the saved [exclusions](#filters): an exclusion hides
every row that contains a text, with whatever else THOR found on it, and only
in the Timeline and the Case view.

## Rules

The **Rules** view shows the case from the side of THOR's rules: not the
objects and what matched them, but each rule and what it matched. This is
where the noise of a case shows, and where a noisy rule is
[muted](#muted-rules) knowing what that does.

On the left is every rule and heuristic that gave an object a score, the one
that matched most objects first, with its score and its number of objects.
An object is an object on one host: a file that THOR logged three times is
one object, the same path on two hosts two. **Filter rules** finds a rule by
name or kind; the kind, the order (most objects, highest score, most objects
it alone matched, name) and **Muted only** narrow the list. The view opens
on the rule with most objects.

On the right is the chosen rule:

- its kind, its score, its objects and rows, its hosts, how many of its
  objects no other rule with a score matched (**alone on 99 %**) and when
  they were seen; then its objects by THOR's score: Alerts, Warnings,
  Notices, Info and Low. A rule that alone matched many objects of one
  folder is often noise; one that matched a few objects with other rules
  rarely is.
- **Mute in the whole case**, with what that would do: how many objects
  would lose their score, how many keep one because another rule matched
  them or because their score comes from more than their reasons, and how
  many get a lower one. A warning names the Alerts and Warnings that would
  lose their score. In a case of several hosts, **One host** and a host
  mute the rule there alone, and the line says what that would do on that
  host. A muted rule shows **Unmute** for each of its entries.
- **Objects**: one row per object, THOR's highest score first, with its score
  now (THOR's struck through beside it where a mute changed it), host, type,
  rows, the other rules that matched it and when it was last seen. The
  headings sort. A row opens the row with THOR's highest score of that
  object in the evidence details.
- **Where**: the folders of its objects, grouped as deep as most of them
  stay together (all of `C:\Windows\WinSxS\<component>` is one folder),
  Windows paths without regard to case; the objects without a path by type;
  its hosts, each of which narrows the view to that host; its types of
  object.
- **Also matched**: the other rules that matched its objects, with the number
  of objects they share; a click shows that rule.
- **About the rule**: what THOR's log says about it, such as its
  description, author, date, references, tags and known false positives.

In a case of several hosts, the host above the list narrows the whole view
to one host: its rules, their objects and every count. The counts are made on
THOR's scores, so a muted rule keeps its place; **Muted only** finds the
muted ones and counts them. **Apply the muted rules** in the bar above the
list is there while a rule is muted: switched off, every view shows THOR's own
scores and the list is kept.

The view reads the case once after an import or a receiver publication
(about two seconds for 80,000 scored rows) and is quick after that; a mute
does not read it again. The address holds the rule and the host, so a link
opens the view at the same rule.

## System

The **System** view shows one system of the case, section by section: three
trees, the processes that ran when THOR scanned it and its file system and
registry as far as the log names them, and a [list](#lists) for each kind of
object a forensic examination asks for, such as its services, its network
connections and its users. Above them, **System** chooses the system, by
host, or by file for an audit trail that names no host. A system is one
scan: a host that was scanned twice is listed twice, with its scan ID. The
view opens on the system with the highest score.

The sections are on the left, the trees first and then the lists by group,
each list with the number of its objects. A system has the lists its log has
objects for, so a Linux system has no firewall rules and a Windows system no
kernel modules. In a narrow window the sections are a list to choose from
beside the system. Systems and sections are read again each time the view is
opened, so that what a receiver added is there.

An entry of a tree or a row of a list opens in the evidence details, where
it can be tagged, commented and bookmarked as in the Timeline. In the
details of an event, **System** in the **Related** row leads the other way:
it opens this view at the event's place, the process in the process tree,
the file in its folder, the key or value in the registry tree, with the tree
expanded down to it. It is offered for the events that have such a place.
**Image in file tree** in the [process details](#process-details) opens the
file tree at the image of a process.

No section applies the saved exclusion filters or the date window: they show
what the scan logged about the system. [Muted rules](#muted-rules) apply:
the scores of the trees and lists leave them out.

### Minimum score

**Min score** in the toolbar of every section opens the slider and the
shortcuts of the Timeline's filters: any score from 0 to 100, or the start of
a score band (21+, 40+, 60+, 81+). The button then names the choice, such as
**Score 60+**, in the colour of its band. The choice holds for the whole
view: the process tree, the file system, the registry and every list keep it
from one section to the next. It ends when the view is asked to show one
entry (**System** in the evidence details, a file path of a list), which may
have a lower score, and with **Clear the filters** of an empty table.

In a tree a folder, a key or a parent process stays when something below it
reaches the score. This thins a file tree in which one frequent rule scores
thousands of files: in a Windows audit trail two Sigma rules with the score
50 gave about 2,300 of the 3,600 scored objects, and **60+** leaves the branches
with the other findings.

### From one section to another

Two kinds of value lead from a row to the other sections of the same system:

- **An account**, underlined with dots: the **User** of a process, the
  **Owner** of a file, the account a service or a scheduled task runs as,
  the user of a connection or a logon session. A click opens a menu of that
  account's traces (in **Users** and **Logon sessions and profiles**, where
  the account is the row itself, the icon behind it does): its processes, the files and folders it
  owns, its network connections, the services that run as it, its scheduled
  tasks, its logon sessions and profile, and its entry in **Users**; a list
  is offered when the system has it. Choosing one opens that section and
  narrows the system to the account: **Account: …** beside the system names
  it, and its close button shows every account again. While it is set, the
  process tree keeps the account's processes with the processes that started
  them, the file tree the files and folders it owns with the folders that
  lead to them, and each list that names accounts its rows; the other
  sections show everything. Accounts are compared without the computer or
  domain THOR writes before a Windows account, so `HOST\wpadmin` and
  `wpadmin` are one, and whatever their case. `NT AUTHORITY\SYSTEM` and a
  service's `LocalSystem` are different names and are not matched.
- **A file path** in a list, with the tree icon behind it: the image of a
  service, an autorun or a connection's process, a program of the execution
  list or a firewall rule, a task file, a share, a home directory, a
  download, a recent file. The icon opens the file tree at that path. When
  the log names no object there, the tree says so and stays open as far as
  it reaches. A value that is a command line, or a path with a variable such
  as `%SystemRoot%`, has no icon.

THOR records the owner of a file, not who created or changed it, so the file
tree can show what an account owns and not what it wrote. An MFT entry has
no owner, and neither has a file THOR could not read.

### Processes

The process tree shows what ran on the system when THOR scanned it and which
process started which. From **Open full tree**, **System**, or with a process
open in the details, it shows that process's system with its row marked.

| Column | What it shows |
|--------|---------------|
| **Process** | The name, indented below its parent. The arrow collapses and expands its children. **Not logged** marks a parent THOR names without an object of its own, as in the [process tree](#process-tree). The command line is the row's tooltip. |
| **PID**, **User**, **Session**, **Started (UTC)** | As THOR recorded them. |
| **Network** | The ports the process listens on, and the number of its connections to a remote address. |
| **Memory** | The number of PE-Sieve's findings for the process's memory. |
| **Score** | The score of the process's event. |

A row opens the process in the evidence details, and the address then names
it (`view=system&event=<event ID>`). The field above the tree filters by
name, path, command line, user, session, PID or listening port (`:443`), and
**Network** and **Memory findings** keep the processes that listen or
connect and that PE-Sieve reported on; each shows how many of the scan's
processes it holds. **Min score** keeps the processes that reach a score
(see [Minimum score](#minimum-score)). A filter keeps the
processes that started a match, so that it stays in its place. With the
focus on a process, **Up** and **Down** move to the next one, and **Left**
and **Right** collapse and expand it.

It is the same snapshot as the process tree in the details, with the same
limits: it is not a history of process starts. THOR writes every running
process to an audit trail and to a standard log, so this tree is complete in
both.

### File system and registry

**File system** and **Registry** show the paths that the scan logged, as a
tree that is read level by level: expanding a folder or key reads what is
below it.

**These trees hold only what is in the log.** The system can hold files and
keys that THOR did not log, and the view says so above each tree:

- An audit trail names the files THOR examined, so its file tree is dense. A
  standard log names the files with findings; its tree is the folders that
  lead to them.
- THOR does not log the whole registry in either kind of log. The tree holds
  the keys and values its modules examined, and the keys of the services.
  THOR writes a key as the module read it, so the roots are names such as
  `SOFTWARE`, `SYSTEM`, `ROOT` or a hive's GUID and not the hives of the
  registry editor.

| Column | What it shows |
|--------|---------------|
| **Name**, **Key or value** | The entry, indented below its parent. The arrow expands and collapses it. A Windows path or key is one entry whatever its casing; a Unix path is not. |
| **Logged as** | The object types THOR logged for the entry itself, such as `file, MFT entry`. Empty for a folder or key that only leads to logged entries. |
| **Owner** | In the file tree, the owner THOR recorded for the file or folder; a click leads to [that account's other traces](#from-one-section-to-another). |
| **Below** | The number of logged paths below the entry. |
| **Score** | The highest score of the entry's own objects, filled, or, outlined, the highest score below it. |

The file tree places every object that names one file or folder at that
path, so an entry shows all that the log knows about it:

- by its entity: a file, an MFT entry, an AmCache or shim cache entry, a
  process start, a service's image, a scheduled task's file, a jump list
  entry, a download and an antivirus exclusion;
- by a path inside the object: a process and an autorun entry at their
  image, a firewall rule at its program, a network share and a shellbag at
  their folder, a PowerShell module at its file, and on Linux a kernel
  module at its file, a systemd service at its unit and a user at the home
  directory.

A path given with a variable, such as `%SystemRoot%\…`, or inside a command
line is not placed. Event log entries are no source either: THOR logs the
entries with findings, not the log, and an event log found on a disk can be
that of another computer, whose paths would then appear in this system's
tree. The registry tree places registry keys and values, and a service at
its key; a value is the last part of its path.

In an audit trail, a path that such objects name while the log has neither a
file nor an MFT entry for it is marked **referenced**: a program the shim
cache or the AmCache remembers, a folder a shellbag names, the image of a
process. The file may be gone, or THOR did not examine its folder.
**Referenced only** keeps these paths and the folders that lead to them. A
standard log has file objects for findings only, so there the mark and the
filter are left out.

Choosing an entry opens the object with the highest score that THOR logged
for it, a file before the MFT entry of the same path; choosing a folder or
key without an object of its own expands it. **Min score** keeps the entries
that reach a score or hold one that does, which leaves the branches that
lead to findings (see [Minimum score](#minimum-score)). The search field lists the paths that contain its text,
whatever their level, the highest score first; the tree icon of a result
shows it in the tree. A level shows its first 2,000 entries and a search its
first 500 paths; each says how many there are, and **Load … more** adds the
next ones. **Up**, **Down**, **Left**
and **Right** work as in the process tree.

Every column can be widened or narrowed, the tree itself too, in the process
tree and the lists as well: drag the right edge of a column's heading, or
focus it and press **Left** or **Right**; a double-click restores the
default. The column grows or shrinks and the columns after it move along;
the room that is left is to the right of the last one, and a window narrower
than the columns scrolls sideways. The browser keeps the widths.

A table that a filter leaves empty says so: it names the filters that narrow
the view, the text, the minimum score, **Referenced only** and the account, and
**Clear the filters** removes them.

### Lists

A list has one row for each object THOR logged, with the fields of its type
as columns, the highest score first:

| Group | List | What it holds |
|-------|------|---------------|
| Execution | **Program execution** | What the AmCache, the shim cache and THOR's process starts name: the program, when it was last seen and how often it started. |
| Persistence | **Services** | Windows services and systemd units with their image or command, start type and account. THOR logs a Windows service once for each control set, so a service has up to three rows that differ in **Key or unit**. |
| Persistence | **Scheduled tasks** | Scheduled tasks, the tasks of the registry and cron jobs with their command, user and last run. |
| Persistence | **Autoruns** | Autorun entries, WMI startup commands and WMI event bindings. |
| Network | **Network connections** | One row for each socket of a running process: the process, the state, the local address and the peer. A listening socket has no peer. |
| Network | **Firewall rules**, **Network shares**, **DNS cache and hosts file** | As THOR lists them. |
| Accounts | **Users**, **Logon sessions and profiles**, **SSH authorized keys** | Windows and Unix users; LSA sessions, logged-in users and user profiles; the keys of `authorized_keys` files. |
| User activity | **Browser history and downloads**, **Recent files and folders** | Page visits and downloads; jump list entries and shellbags. |
| System | **Kernel modules and eBPF programs**, **Mutexes, pipes and events**, **Antivirus exclusions**, **Environment variables** | As THOR lists them. |

A row opens its object in the evidence details. The field above a list
filters its rows by any of their values, **Min score** keeps the rows that
reach a score, and a click on a column's heading sorts by it, a second one the other
way round, a third one by score again. The columns can be widened as in the
trees. A list of several object types has the column **Logged as**. A list
shows its 5,000 rows with the highest score first; when it has more, it says
how many, and **Load … more** below the rows adds the next 5,000. The filter
and the order cover the rows that are loaded.

As in the trees, **a list holds only what is in the log**: an audit trail
names every object THOR examined, a standard log those with findings and the
ones THOR reports for every scan. Handles, loaded modules and the full event
log are not lists, because THOR does not log them as objects of their own.

Each level is computed from the events when it is asked for, and so is each
list; nothing is stored for them in the case. In a scan with about two million rows the
top two levels of a file tree take a second or more, a level further down a
few tenths of a second. The paths inside objects are read once for each
state of the case's data and kept in memory.

### Pivots

The inspector's **Location**, **±30 min**, and **Entity** buttons (**System**
beside them opens the [System](#system) view instead) and the right
click's **Show related events** actions replace the filters with what the event
relates to: its parent path, the 30 minutes on either side of it, or a value of
it as the search. Saved exclusions stay. A notice names what the pivot shows and
the filters it cleared. Of a command line or a detection summary, the parent
path and the **Filename** are those of the program or file it names, which `Shift+P`
and **Exclude path** use too: `C:\WINDOWS\System32\` and `Taskmgr.exe` for
`"C:\WINDOWS\System32\Taskmgr.exe" /2`, and `ctfmon.exe` without a location
for `Sigma rule … · \ctfmon.exe · /QuitInfo:`. Switches such as `/2`, `-k`, or
`--user` are not paths; an unquoted Windows path keeps its spaces.
A process whose command line THOR kept without its program, such as
ctfmon.exe's `/QuitInfo:…`, offers its name from the title as the **Filename**.

- **±30 min** and **Based on time** select the event, list the window oldest
  first, and bring the event into view; scrolling up loads the rows before it.
  The order lasts until a reset or until you choose one, and it does not replace
  the order stored for the case. Both are disabled for an event without a
  timeline time.
- **Location**, **Entity**, and the other search actions keep the order. They
  bring the selected row into view when the search lists it on its first page,
  and otherwise show the top of the list.
- **Undo** on the notice or the histogram's **Back to previous selection** returns
  to every filter, the time range, the order, and the selected event from before
  the pivot. **Forward to next selection** applies the pivot again. A step over a
  selection made after a pivot changes only the time range, as before.
- On narrow screens, a pivot closes the details drawer so that the table shows.

The scope-bar views, **Reset table filters**, and **Reveal in timeline** remain
deliberate resets: they start a new history and show no notice.

### Investigate an event with AI

**Investigate** in the same row of the details starts an AI agent run that is
about this one event. The dialog shows:

- **Time**, which is always on: the agent reads what happened around the
  event, and around every event a dimension adds.
- **Same folder**: up to ten events that name the folder of the event's file,
  or of a process's image.
- **Same account**: up to ten events of account activity that name the
  event's account: processes, log entries, sessions, tasks, web visits and
  the like. Files are left out, because every file of a user's profile names
  the account in its path.
- **Same rule**: up to ten events that one of the event's rules also matched.

Each dimension shows the value it searches the case for. One the event has
nothing for is disabled and says why: a file directly below a drive or a
top-level folder has no folder of its own and a system folder such as
`System32` holds too much, a system account is no lead, and
an event without a rule match has no rule. With every dimension off the agent
assesses the event alone, with the time around it: one assessment, of the row
the investigation was started from.

The service selects these events with literal searches; the model does not
choose what is searched, and a common account or folder also brings ordinary
events. The agent may annotate the event and what the dimensions found; the
events around them are context it reads. The dialog shows **Where evidence
goes** and offers a **Dry run**, as Start Agent does, and **Start** is
disabled with the reason when no model provider is set up. After the start
the Agents page opens with the run, whose name ends with the event's ID; its
verdicts and comments appear on the events as those of any run. A run is
limited to 30 minutes, 100 model calls and 1,000,000 tokens; with every
dimension full it assesses 31 events, which took about 50 seconds each in a
first run. See
[agent scenarios](agents/scenarios.md#event-investigation-scenarios).

## Case review

The Case view is an assessment-aware chronological review rather than the
complete event stream. It has four lanes and opens on **Actionable**:

| Lane | What appears there |
|---|---|
| **Actionable** | Any event an analyst confirmed as malicious or suspicious, any event with a human tag, comment, or bookmark, plus events with a decisive (confidence `>= 0.7`) malicious or suspicious effective AI assessment, however confident a benign one is. The comments that record an analyst's verdict do not count as such a comment. |
| **Needs review** | Harmful AI assessments that are all below `0.7`; otherwise a highest-confidence assessment that is unknown, invalid, or below `0.7`; a decisive benign assessment on an event scored 60 or higher (THOR's Warning band and up), marked **Confirm benign**; and legacy or otherwise unclassified AI annotations that do not have a structured assessment. |
| **AI-cleared** | Events scored below 60 whose highest-confidence effective assessment is decisive and benign, provided there is no harmful assessment and no human annotation. These are deliberately absent from the default Actionable lane but remain fully inspectable. |
| **Dismissed** | Events dismissed by a human analyst. A human verdict, confirmed or dismissed, takes precedence over every AI result. |

For each event and scenario, the newest active non-dry-run assessment is
effective. Matching assessments are grouped by verdict and confidence class so
several workers agreeing on the same decision appear as one consensus card,
with the contributing runs still available as sources. The card preserves the
verdict and confidence range and shows a representative summary,
provider/model/worker, assessment time, evidence-reference count, and the
contributing scenario/run sources; in the Case view these sources sit behind
**Details**. The underlying assessment records also
retain their scenario and schema versions and concrete evidence event IDs.
A harmful verdict outweighs the others: when any effective assessment is
malicious or suspicious, the most confident of those alone determines the
Case lane, however confident a benign or unknown assessment is. Otherwise the
highest confidence determines it, and lower-confidence disagreement remains
visible without overruling that result. A benign AI verdict never clears an
event scored 60 or higher on its own: the event waits in **Needs review**,
marked **Confirm benign**, until the analyst dismisses or confirms it. The
cards are ordered by confidence. When two or more workers reach different
conclusions, the cards also label the leading or tied conclusion.

The evidence inspector exposes structured worker conclusions on a dedicated
**Assessments** tab. The separate **Comments** tab is the writable free-form
annotation trail and always distinguishes those notes from structured assessments,
with a link back to the assessment history when assessments exist.

Equivalent cross-run decisions do not generate repeated narrative comments.
An assessment with a different verdict or one that crosses the `0.7` confidence
boundary is a material decision change and may add one new supporting comment.
The full structured assessment history remains retained in the case database
for audit and rollback even when reworded supporting comments are collapsed.

The toolbar has two rows: the lanes and the view's actions, then the lane's
selection box, search, score filter, filters and order. Neither row wraps at
1440 px with the inspector closed; a narrower view wraps them. Filter a
lane by assessment, comment, tag, or bookmark and by analyst/AI origin. A
verdict counts as an analyst comment for these filters. **Search this lane**
keeps the items whose text matches, as the Timeline's search does, and the
score filter keeps those from THOR's Notice (40), Warning (60) or Alert (81)
band up; above the list, `12 of 304 timeline points` then counts the matches,
while the lane controls still count the whole lanes. Order a lane by **Time**,
newest or oldest first, or by **Score**, highest or lowest first; ordered by
score, the items stand under their score band instead of their day.

An analyst gives an item a human verdict from its row or card, from the
selection's **Verdict** menu, by key, or from the inspector's
**Verdict** menu. **Confirm as** malicious or suspicious moves it to
**Actionable**. **Dismiss as** not relevant, an incorrect AI interpretation,
false positive, benign/expected, duplicate, out of scope, or other moves it to
**Dismissed**; **Other** in the Case view asks for a note. A new verdict replaces the
current one. **Restore** ends a dismissal and **Withdraw confirmation** ends a
confirmation, as **Undo** after a verdict does: the item returns to the lane
its annotations and AI assessments give. Each verdict adds an analyst comment
that starts with `Human decision:`, and the exports name the current verdict.
Those comments are the item's audit trail: a card lists them in quiet lines,
and like the lanes they do not earn an item the **Analyst** mark.
Agents read a confirmation as authoritative context and keep analyzing the
event; they skip a dismissed one. Dismissed items remain in the evidence store;
dismissing is different from deleting a saved case on the setup page.

The Case view keeps its lane, filters, sort order, loaded items, and scroll
position across view switches. A verdict, a restore, or an annotation change
reloads as many items as were loaded, so the list stays where the analyst was.

An item is one source record. Its timeline points in the lane, for example a
file's ACCESSED, MODIFIED, and CREATED times, appear together where the first
of them falls, and each point opens in the inspector. A point that loads with a
later page joins its item. A verdict or restore covers every point of the
record, decided on the server, also the points not loaded yet and those no
annotation had brought into the case; the inspector's **Verdict** does the
same. A dismissed record therefore leaves the lane and its export whole, and a
confirmed one brings all its points into **Actionable**. One **Undo** returns
each point to the decision it had before. The server saves a decision whole or
not at all; a refused one changes nothing and the view says why. Records that
earlier versions decided one point at a time keep those decisions until their
next verdict. The lane counts and the item count above the list count timeline
points.

Select items with their boxes: Shift-click selects every item from the one
chosen last, and the box at the start of the second toolbar row selects every
item of the lane, loading the pages still to come, up to 500 items. A bar under
the toolbar counts the selection and gives it one **Verdict** with one reason
(one note for **Other**), or **Restore** in **Dismissed**, and **Clear
selection**; one **Undo** covers the whole selection. A decision that is being
saved locks only its own rows, so the analyst can go on with the next item.

The view opens as a compact **List**: one row per item with its selection box, time, score,
object type, title and path, the leading AI verdict (**AI notes** for AI
annotations without a structured assessment), an **Analyst** mark when an
analyst annotated it (the confirmation instead when it is confirmed), and the
**Verdict** control (**Restore** for a dismissed item). **Cards** adds each item's
assessments, comments, tags, and bookmarks. The browser keeps the choice for
every case. The inspector's Overview shows the selected point's type, times,
source, and object ID, so the cards show only the path and the points' times.

The selected Case lane can be exported as CSV or a printable HTML report.
Exports honor the lane, selected annotation types, origins, search, score
filter, and order, and the report names the search and the filter.
A CSV text cell that starts like a spreadsheet formula (`=`, `+`, `-`, `@`, a
tab, or a carriage return) is written with a leading apostrophe, so it opens as
text; the Score, Source Line, and AI Confidence columns stay numbers.

**View in Case** on an agent run card opens the Case view on that run's items:
the events it assessed or still annotates. A bar under the toolbar names the
run, and **Show all items** clears it. While the filter is on, the lane counts,
the pages, the item rows, and the exports cover only the run's items, and each
item stays in the lane that every run's assessments and the analyst's verdicts
give it. An item holds the run's timeline points of its record; a verdict
covers every point of the record, as it does without the filter.

The Case view has keys of its own while it is shown; see
[Keyboard shortcuts](#keyboard-shortcuts). `j` and `k` step through the items
and open each in the inspector, `x` selects the current item, `1` to `9` give
the verdicts in the order of the **Verdict** menu, which shows each key, and
`0` restores the items or withdraws their confirmation. A number key acts on the
selection, or on the current item when nothing is selected; in **Dismissed** it
does nothing, as the rows there offer only **Restore**. `Shift+F10` or the
context-menu key opens the event menu on the current item, `/` focuses the
lane's search, and `Esc` clears the selection.

![Assessment-aware Case review](../images/case-review.png)

## Agent Management

Agent Management configures model providers, views and edits existing scenario
files, starts one or more scenario runs, and shows live status, investigation
steps, traces, statistics, and attributed annotations. Completed run
annotations can be rolled back without changing the immutable timeline.

**Start Agent** shows each selected scenario's description, the limits a run
starts with (runtime, LLM calls, actions, steps, and depth), and a cost guide.
The guide is an estimate from the case's completed and partial runs of the
scenario: the median of their tokens and LLM calls, the range of their tokens,
and how many stopped at the LLM call limit. Without such runs it says that
there is no estimate and which limits end a run. **Max actions** shows the
scenario's limit; leave it empty to use that limit.

A run card leads with its **Outcome**: the run's AI verdicts (malicious,
suspicious, benign), how many of its items an analyst confirmed or dismissed
and how many are open, and its three most severe items that are not dismissed.
A run that only tagged, commented, or bookmarked says how many events it
annotated; a run that left nothing, a run whose changes were undone, and a dry
run say so. The heading says when the outcome is partial: **so far** while the
run works, **incomplete** for a partial run, and **before the stop** for a
cancelled or failed one. Runtime, LLM calls, tokens, and actions follow; the
other counters, and the start and end times in UTC, are under **Run details**.

The page shows the 50 newest runs; **Load more runs** adds the next 50. The
counts in its header and the cost guide of **Start Agent** read the runs it
shows. The page loads the outcomes of its runs in one request; a card says
**Loading the outcome…** until its outcome arrives, and says why when it
cannot be loaded, with **Retry**. **Refresh** stays busy until the runs and
all their outcomes are loaded again: an analyst's decisions on a run's items
change its outcome without changing the run. A card's trace panel shows the
newest entries; **Open full trace** reads, filters, and exports the whole
trace (see [Investigation trace](agents/trace.md)).

A scenario that starts from one event, such as the built-in **Event
investigation**, is listed under **Scenarios** and can be edited there, but
**Start Agent** does not offer it: it starts with **Investigate** in the
details of an event (see
[Investigate an event with AI](#investigate-an-event-with-ai)).

See [agent configuration](agents/config.md) and
[agent scenarios](agents/scenarios.md) for setup and safety details.

## Keyboard shortcuts

Timeline shortcuts are disabled while focus is in an input or textarea and do
not intercept Command/Ctrl/Alt combinations. On narrower screens, while the
details drawer is open, `b` and `t` act on the event it shows, `Left` and `Esc`
go back in reference inspection, and `Esc` closes the drawer when there is
nothing to go back to. While the filters drawer is open, `/` and `c` focus and
clear its search box. The other shortcuts would change the timeline behind a
drawer and do nothing. While the event menu is open, `b`, `t`, `Shift+F`, and
`Shift+P` act on the event it opened on, and the other shortcuts do nothing.

| Key | Action |
|---|---|
| `j` or `Down` | Select the next event. |
| `k` or `Up` | Select the previous event. |
| `Enter` or `Right` | Open/show details for the selected event. |
| `Left` or `Esc` | Go back in reference inspection or close details. |
| `b` | Toggle the analyst bookmark. |
| `t` | Focus the tag input; opens the closed details of the selected event first. |
| `/` | Focus evidence search; on narrower screens it opens the filters drawer first. |
| `Shift+F` | Add the selected entity to exclusions, after a confirmation that counts the rows it hides. |
| `Shift+P` | Add its parent path to exclusions, after the same confirmation. |
| `d` | Clear the histogram selection. |
| `c` | Clear search. |

### Case view

While the Case view is shown, these keys act on it, under the same rules: not
in a text field, a dialog or an open menu. The Timeline's keys do not act there.

| Key | Action |
|---|---|
| `j` or `Down` | Make the next item the current one and open it in the inspector. |
| `k` or `Up` | Make the previous item the current one. |
| `x` | Select or unselect the current item. |
| `1` … `9` | A verdict on the selected items, or on the current item, in the order of the **Verdict** menu: `1` Confirm as malicious, `2` Confirm as suspicious, `3` to `9` Dismiss as Not relevant, Incorrect AI interpretation, False positive, Benign / expected, Duplicate, Out of scope, Other (asks for a note). |
| `0` | Restore the items, or withdraw their confirmation. |
| `Shift+F10` or `Menu` | Open the event menu of the current item (`Menu` is the context-menu key). |
| `/` | Focus the lane's search. |
| `Esc` | Clear the selection. |

## Accessibility

Every view of an open case has the same landmarks, so a screen reader can move
between its parts. The case header is the banner, and its view buttons are the
**Case views** navigation. The view is the one main region, named by its
level-1 heading: `Timeline: <case>`, `Case: <case>`, `Agents: <case>` or
`Operations: <case>`. On the Timeline, the filters panel is the **Filters**
region; on the Timeline and in the Case view, the details of the selected
event are the **Evidence details** region, headed by the event's title. The
histogram is headed **Evidence over time**, and the Agents view **Agent
Management**. On narrower screens the filters and the details open as dialogs
instead. The first `Tab` on the page reaches **Skip to main content**, which
appears while it has the focus and moves the focus past the header to the main
region. The start page has its header as the banner and its content as the main
region.

From the keyboard, `/` moves to evidence search in the filters, `Enter` opens
the details of the selected event, and `t` moves to their tag input (see the
table above). In the details, who added an AI tag or bookmark, and the
reference an event was reached by, are tooltips that open on keyboard focus as
well as on hover. A dialog's close button is named **Close dialog** unless the
dialog names it more precisely. A [guided tour](#guided-tours) is a dialog
that is not modal: it is named by the title of its step and described by the
step's text, which is announced when the step changes, and the rest of the
page stays reachable with `Tab`. The browser import speaks through one status
line, at its milestones only: each phase, and every quarter of the upload and
of the import. It says when the import completes, fails or is cancelled, and
the focus then moves to the summary, the failure or the import form.

## Older imported cases

Cases whose Parquet schema predates `raw_record` remain usable, but their **Raw
JSON** tab shows a re-import notice. Re-import the original log with the current
THOR Lens version to preserve complete source records and current import
diagnostics. `thorlens import --replace` keeps the previous case, with its notes,
in a hidden directory; see [Replacing a case](importing.md#replacing-a-case).
