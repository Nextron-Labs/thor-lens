# Usability review

A task-based review of THOR Lens v0.7. It covers workflow friction, clarity, and
behavior. Spacing, sizing, and other visual consistency are covered separately
in [`../visual-review/`](../visual-review/README.md).

The walkthrough was done on `4ba2e87e`. The findings were then checked again on
`778faf4f`, the state of `master` on 2026-11-08, so they describe that version
unless they say otherwise.

## Method

- Built the application and served it against scratch copies of four cases, so
  no repository case data was modified:
  - a single-host Windows audit trail: 1.8 M timeline points, 528 AI
    assessments, about 1,000 tags, and 4 agent runs;
  - a small THOR v11 audit;
  - a sealed network-receiver case;
  - a two-host standard THOR log.
- Worked through the main analyst tasks at 1440×900, then repeated them at a
  375×812 touch viewport:
  - open a case and find the most important evidence;
  - inspect a detection and understand why it fired;
  - pivot to surrounding activity;
  - bookmark the evidence and undo the bookmark;
  - review and dismiss AI findings in Case;
  - start an agent and read its run results;
  - switch to another case;
  - check Operations and Settings.
- Each finding was confirmed in the running UI and traced to the code.

The re-check on `778faf4f` used the Windows and two-host cases at both viewport
sizes. It differs from the walkthrough in these ways:

- L2, L3, and the filename extraction in M6 were re-checked in the code only.
- The Setup and Operations timestamps in L5, the case-list details in L4, and
  the position of Exclusions in M4 were not re-checked.

## What works well

- The no-results state lists the active filters that caused it.
- `j`/`k`/`b` keyboard triage works, and actions show an Undo control.
- The **Reasons** tab is clear: the rule, its description, the sub-score, and
  the matched strings with their field paths.
- The deactivate dialog explains what will stop (MCP requests, AI workers,
  other tabs) and what is kept.
- **Connect AI** gives copy-ready commands for each client, including an SSH
  tunnel.
- Dismissing a Case item takes two clicks (the icon, then a reason), shows an
  inline Undo, and updates the lane counts.

## Findings

Priority reflects analyst impact × frequency. **Bug** marks behavior that is
clearly unintended.

### High

#### H1 · "Last N days" presets land on an empty window (bug)

> **Fixed.** The presets now count back from the latest observed evidence in the
> configured window, ignoring `scheduled` time-basis rows and `NEXTRUN`. Each
> button's tooltip names the end day. Verified on the Windows case: **Last 7
> days** gives `2026-07-31 → 2026-08-06` (492,987 results), and **Last 2 days**
> gives `2026-08-05 → 2026-08-06` (101,770 results).

**Repro before the fix:** On the Windows case (scanned 2026-08-06), choose
**Last 7 days**. The range becomes `2026-08-21 → 2026-08-27`, which contains 1
timeline point, a scheduled task's `NEXTRUN` time.

**Cause:** The presets counted back from the latest timestamp in the *last
histogram bar*. That timestamp includes future-dated evidence such as
scheduled-task `NEXTRUN`.

**Where:** `web/src/hooks/usePresetAnchor.ts`,
`web/src/hooks/useLatestEvidence.ts`

#### H2 · The first screen of a case shows noise, not findings

> **Fixed.** A case opens on **Score · highest first** unless the analyst chose
> another order. Without a range, the histogram's axis fits the result: the
> shortest stretch holding at least 95% of its timeline points, with finer bars.
> **Case range** shows the configured date window, and **Show full case** is the
> only control that adds outliers. Verified on the Windows case: the first row
> has score 92 instead of a `NEXTRUN` row without a score. The axis is
> `2024-04 → 2026-08` in week bars instead of `2000-01 → 2026-08` in month bars.
> With **Min score 70+** it is `2026-01 → 2026-08` in day bars and reads `336 of
> 350 selected`. **Case range** gives `2000-01 → 2026-08` instead of
> `1899 → 2106`.

**Before the fix.** On opening a case:

- **Time · newest first** puts future scheduled-task `NEXTRUN` rows with no
  score at the top. This happens in both the single-host and the multi-host
  case.
- The histogram spans 2000–2026, so the incident occupies a sliver at the right
  edge. With **Min score 70+**, the 350 matching points are nearly invisible.
- **Case range** widens the axis to 1899–2106, because outliers are included,
  which squashes the real evidence further.

**Fix:**

- Open on **Score · highest first** or on the detection-bearing view.
- Alternatively, sort newest-first but anchor it to scan time and exclude
  future scheduled kinds.
- Auto-fit the histogram to the filtered result.
- Make **Case range** mean the configured window, and keep **Show full case**
  as the only way to include outliers.

#### H3 · Pivots silently wipe the analyst's filters

> **Fixed.** A pivot still replaces the filters, because that is what it is for,
> but a notice names what it cleared, and **Undo** there or the histogram's **Back
> to previous selection** restores them. **±30 min** and **Based on time** select
> the event, list the window oldest first, and bring the event into view; rows
> before it load on scrolling up. Verified on the Windows case: **Min score 70+**
> with 12 results becomes 9,596 with the notice, and Undo returns the 12. From an
> unscored event under the score sort, the 9,463 results are oldest first with the
> event selected and in view at 1440×900 and 375×812.

**Repro before the fix:** Several pivots call `resetFilters(...)`:

- the inspector's **Location**, **±30 min**, and **Entity** buttons;
- the context menu's **Show related events** actions.

These clear min score, types, hosts, tags, and annotation filters without
warning. For example, **±30 min** with **Min score 70+** set returns the filter
to 0+ (12 results become 9,596).

**±30 min** also keeps the score sort. From an unscored event on the Windows
case, the 9,463 results are score-ordered, and the seed event stays selected at
row 46, off-screen. The table does not scroll to it.

**Where:** `web/src/App.tsx:660-697`, `web/src/hooks/useTimelineFilters.ts:414`

**Fix:**

- For time pivots, switch to chronological order and scroll to the seed event.
- Add a filter history (Back restores the full filter state), or offer *add to
  filters* next to *replace filters*.

#### H4 · The inspector gives evidence about a third of the screen and hides key tabs

> **Fixed.** The tabs wrap, so all of them stay on screen. The tag footer is one
> row (51 px), with the quick tags in a popover and the event's tags on
> **Overview**, which also leads with the AI verdict and shows the subject's
> command line, parent, user, path, and hash. From 1440 px wide, the inspector
> takes the full height. The histogram then spans the filters and the table,
> not the table alone, so its controls stay on one row and Auto keeps its bar
> size on this case. Below 1440 px it stays above the inspector. Verified on the
> Windows case at 1440×900 on an annotated 4688 event: the inspector grows from
> 605 to 858 px, its scrollable content from 284 to 645 px, and the table keeps
> its position.

**Observed before the fix,** at 1440×900:

- The inspector starts below the full-width histogram.
- The tag footer (input, AI tags, and 8 quick-tag chips) takes 125–185 px.
- That leaves 310–345 px of scrollable content.
- For an event with AI annotations, the tab list is 575 px wide inside a 364 px
  container. **Reasons**, **Refs**, and **Raw JSON** are off-screen, and the
  list scrolls sideways with no overflow indicator.
- **Overview** shows neither the AI verdict nor the key subject fields. For a
  4688 process-creation event, the command line is only under **Subject**.

**Where:** `web/src/components/DetailPane.tsx:968`

**Fix:**

- Let the inspector span the full height and keep the histogram above the
  table only.
- Collapse the tag footer to one row, with quick tags in a popover.
- Wrap the tabs, or move the overflow into a "More" menu.
- In **Overview**, show the verdict plus the 3–5 most relevant subject fields
  (command line, parent, user, hash, path).

#### H5 · The Undo toast never auto-dismisses (bug)

> **Fixed on `master` since the walkthrough** by #89. Re-checked on `778faf4f`:
> the toast is visible 3 s after a bookmark and gone by 8 s.

**Observed on `4ba2e87e`:** After bookmarking one event, the toast stayed on
screen for more than 5 minutes and followed the analyst through Case, Agents,
and Operations.

### Medium

#### M1 · Case review has no positive human verdict

> **Fixed.** A Case item's **Verdict** menu, and the same menu in the inspector,
> offers **Confirm as** malicious or suspicious beside **Dismiss as…**. A
> confirmed item is Actionable over every AI result and shows "Confirmed
> malicious" in the list and on its card. Confirming and dismissing replace each
> other; **Undo**, **Restore**, and **Withdraw confirmation** return the item to
> the lane it came from, because the comments that record a decision no longer
> count as an analyst annotation. The quick tags `suspicious`, `benign`, and
> `false-positive` are retired in favor of the verdicts; stored tags are kept.
> Verified on the Windows case: confirming the 3-point `Startup` item in Needs
> review gives 307 Actionable / 4 Needs review, and Undo gives 304 / 7 again.
> Before the fix, a dismissal and its Undo moved a Needs review item to
> Actionable (304 → 305).

**Before the fix:** The only disposition is **Remove from case as…**. To confirm an AI "malicious"
call, or to escalate a "Needs review" item, the analyst has to bookmark, tag, or
comment, which moves the item to Actionable as a side effect.

There is also a parallel verdict system: the inspector's quick tags
(`suspicious`, `benign`, `false-positive`) overlap with the dismiss reasons
(*False positive*, *Benign / expected*).

**Where:** `web/src/components/CaseView.tsx:603`

**Fix:**

- Add **Confirm** (malicious / suspicious) dispositions next to Remove.
- Retire the verdict-like quick tags, or map them onto dispositions.

#### M2 · The Case view is low-density and duplicates items

> **Fixed.** The Case view opens as a compact list, one 37 px row per item, and
> **Cards** remains one click away; the browser keeps the choice. An item is one
> source record, so one removal and one **Undo** cover all its timeline points.
> The cards keep the provenance behind **Details**, rank AI conclusions only when
> two or more workers reach different ones, and drop the Evidence snapshot.
> Verified on the Windows case at 1440×900: the 304 Actionable points are 232
> items; 18 rows fit in the list, and the whole lane takes 13 screens instead of
> about 190. A card takes 357 px instead of 498. At 375×812 the view no longer
> runs off the screen's right edge, and 9 rows fit.

**Before the fix:**

- About 2 cards fit on a 900 px screen, so the 304 Actionable items need about
  150 screens.
- Each timeline point is its own card. `System.evtx` ACCESSED and MODIFIED
  appear separately and must be dismissed separately.
- Every card shows its full provenance: scenario, run, assessment number,
  provider/model, scenario/worker/schema versions, and timestamp.
- Single-worker cards still carry a "Highest confidence" badge.
- The Evidence Snapshot repeats what the inspector already shows.

**Fix:**

- Add a compact list mode.
- Group cards by object or source record.
- Collapse provenance behind **Details**.
- Show the confidence badge only when two or more workers contribute.

#### M3 · Two score scales and colliding colors

> **Fixed.** Colors, labels, the legend, and the **Min score** shortcuts share
> one band definition: no score up to 20, then Info 21, Notice 40, Warning 60,
> and Alert 81, where Notice, Warning, and Alert start at THOR's own levels.
> The shortcuts are `0+`, `21+`, `40+`, `60+`, and `81+`; the slider moves one
> point at a time. The score colors run gray, pale yellow, yellow, orange, red,
> and the host strip uses teal, aqua, blue, and lavender. Verified on the
> Windows case: **40+** gives 8,653 results, which is all of Notice and above,
> and a slider value of 55 still gives 699. On the 5-host case, no host strip
> uses a score color; before the fix, 21 of 98 strips used the Info green.

Two different threshold sets are in use:

| Use | Thresholds | Where |
|---|---|---|
| Color bands and labels (Info / Notice / Warning / Alert) | 21 / 40 / 60 / 81 | `web/src/utils/thorScore.ts` |
| Filter shortcuts | 30+ / 50+ / 70+ | Min score filter |

For example, a score of 55 is in the 40–59 Notice band and passes 50+, while 45
is in the same band and does not.

Color problems:

- The palette is not ordered: gray → green → blue → yellow → red.
- In multi-host cases, the host-breakdown strip also uses blue and yellow, so
  the same hues encode score and host in the same bar.

**Fix:**

- Use one band definition for colors, labels, and shortcuts.
- Use an ordered score palette.
- Give hosts a categorical palette that shares no hues with the score palette.

#### M4 · Tag sprawl and the tag filter

> **Fixed** in two parts (#299 and #298). The Timeline's Tags filter is
> collapsible, and the browser keeps the choice. Its search ignores case and
> separators. Each tag shows whether a human, AI, or both added it, and
> **All** / **Human** / **AI** narrow the list when the tags come from more
> than one origin. The list scrolls after about a dozen tags. Verified on the
> Windows case: Exclusions starts 776 px into the filter panel instead of
> 1,920 px at 1440×900 (1,903 px at 375×812), and at 432 px with Tags closed.
> On the 193-tag case it starts at 776 px instead of 4,482 px at both sizes.
>
> #298 makes the MCP tools that add tags (`add_tag`, `bulk_add_tag`, and the
> annotation bundle) store each tag in one canonical form: lower case, words
> joined by single hyphens, one spelling for a word agents write several ways
> (`cobaltstrike` becomes `cobalt-strike`), no trailing qualifier such as
> `-indicator`, and one tag for synonyms (`host-compromised` becomes
> `compromised-host`). The reply names the stored tag and what was sent, and
> the tool descriptions ask agents to reuse the tags `list_tags` lists. The
> rule folds the 515 distinct tags of the seven local cases that have tags
> into 478, and the Windows case's 69 into 62. Stored tags are not rewritten,
> so an existing case keeps its variants until they are removed.

**Before the fix:** Agents created more than 80 tags, many of them near-duplicates:

- `cobalt-strike` (140), `cobaltstrike` (10), `cobaltstrike-indicator` (1);
- `compromised-host` (9), `host-compromised` (8).

The filter list has these problems:

- It is flat and always expanded.
- It has no search.
- It does not show whether a tag came from a human or an AI.
- It pushes Exclusions far down the panel (about 1,400 px on `4ba2e87e`).

**Where:** `web/src/components/FiltersPanel.tsx:793`

**Fix:**

- Normalize agent tags against a controlled vocabulary on the MCP tool side.
- In the filter, add search, make the section collapsible, and add an origin
  facet.

#### M5 · Too many unreconciled counts on the first screen

> **Fixed.** The scope bar shows one count, the table results, and its information
> button opens a breakdown that adds up. The two untimed numbers are reconciled:
> 90,130 rows have no timeline time, 89,238 of time kind `UNTIMED` and 892 of
> time kind `INVALID_OUT_OF_RANGE`, whose timestamp cannot be stored. The default
> table leaves those 892 out. **No timeline time** now lists all 90,130.
> Verified on the Windows case: 1,862,784 table results = 1,773,546 on the
> timeline + 89,238 without timeline time; 1,865,482 rows = 1,775,352 timeline
> points + 90,130 without timeline time. See
> [`../timeline-ui.md`](../timeline-ui.md#filters).

**Before the fix.** The first screen of the Windows case shows four totals:

- 1,773,546 timeline points;
- 1,862,784 table results;
- 764,338 records → 1,775,352 timeline points;
- 90,130 no timeline time.

The Time Kind facet separately shows `UNTIMED` = 89,238, which is a second,
different "untimed" number.

**Fix:**

- Show one primary count with a breakdown popover.
- Reconcile or rename the two untimed definitions.

#### M6 · The context menu is thin and extracts the wrong element

> **Fixed.** The event menu offers **Bookmark** (or **Remove bookmark**) and
> **Tag…** first, then the related-event pivots and the copies, and **Exclude
> entity** and **Exclude path** last, each beside its key. They act on the row
> the menu opened on, not the selected one, through the handlers of `b`, `t`,
> `f`, and `p`, so the notice and its **Undo** are that row's; only **Tag…**
> selects the row, to open its tag field. The context-menu key and `Shift+F10`
> open the menu on a focused row. The element, the location pivot, and `p` take
> the program or file an entity names and skip command-line switches. Verified
> on the Windows case: the `\ctfmon.exe · /QuitInfo:` detection offers
> "Filename: ctfmon.exe" and no location, and **Exclude path** on
> `"C:\WINDOWS\System32\Taskmgr.exe" /2` adds `C:\WINDOWS\System32\`; before the
> fix, `p` added `"C:\WINDOWS\System32\Taskmgr.exe" /`. On the two-host Linux
> case, `/usr/sbin/wpa_supplicant -c /etc/wpa_supplicant/wpa_supplicant.conf -u
> -s` offers "Filename: wpa_supplicant" and the location `/usr/sbin/` (981
> results instead of 24). At 375×812 the menu, about 410 px tall, fits on the
> screen.

**Before the fix:**

**Thin menu:** Right-click offers **Show related events** (location, time,
element) and **Copy event ID** / **Copy entity**. It has no annotation or
exclusion actions, although `b`, `t`, `f`, and `p` offer them on the keyboard.

**Wrong element:** For a `ctfmon.exe /QuitInfo:` entity, the element offered is
"Filename: QuitInfo:". The path regex treats `/switch` tokens as POSIX paths.

**Where:** `web/src/components/EventContextMenu.tsx:59`

**Fix:**

- Add Bookmark, Tag, and Exclude entity/path to the menu.
- Ignore command-line switches when extracting a filename.

#### M7 · Agents: launching is blind and results are telemetry, not outcomes

> **Fixed.** **Start Agent** shows each selected scenario's description, the
> limits a run starts with, and an estimate from the case's past runs of the
> scenario (the median tokens and LLM calls, the token range, and how many
> stopped at the LLM call limit), or says that there are none. It counts the
> agents of a multiple start, and **Max actions** shows the scenario default and
> stays empty to use it. A run card leads with its outcome: the AI verdicts,
> how many of its items are open, confirmed, or dismissed, and its three most
> severe items; runtime, LLM calls, tokens, and actions follow, and the other
> counters are under **Run details**. **View in Case** opens the Case view on
> the run's items, with the filter named and **Show all items** to clear it.
> Verified on the Windows case: the partial top-score run reads "87 malicious ·
> 69 suspicious · 16 benign", and View in Case gives 154 Actionable + 1 Needs
> review + 17 AI-cleared = its 172 items; the dialog estimates about 3.1 M
> tokens and 1,080 LLM calls for the rabbit-hole scenario, whose one past run
> stopped at the limit. A card takes 441 px instead of 536 at 1440×900, and
> 501 px instead of 592 at 375×812, with "LLM calls" once.

**Before the fix:** **Start Agent dialog** (`web/src/components/AgentTaskModal.tsx:253, 345`):

- It shows the scenario name, the model, and the redaction settings, but no
  description, goal, limits, or cost guidance. The descriptions are on the
  separate **Scenarios** tab. Three of the four past runs ended **Partial**; two
  of them hit 1080/1080 LLM calls after about 3 M tokens.
- "X agents run in parallel" is placeholder text.
- "0 = use scenario default" is a magic number.

**Run cards** (`web/src/components/AgentRunCard.tsx:587`):

- They show 14 counters, and "LLM calls" appears twice.
- There is no outcome summary and no link to the run's findings.

**Fix:**

- Show the scenario description, its limits, and a token estimate before
  starting.
- Give each run a summary (malicious / suspicious / benign counts and the top
  items) and a **View in Case** link filtered by run.

#### M8 · Terminology

> **Fixed.** The Case view and the inspector say **Dismiss** and **Dismissed**
> for the disposition ("Dismiss as…", "Dismissed · False positive"; #294). The
> rest of the app says **case**: the header names the **Current case**, its
> menu offers **Close case…**, and the dialog asks "Close this case?" and still
> says what stops (MCP requests, AI workers, other tabs) and what is kept. The
> setup page, Connect AI, the receiver's data path, and Operations say "open",
> "close", and "current case" instead of "service case", "activate", and
> "deactivate". Deleting a stored case says **Delete** ("Permanently delete
> case?"), and the dialog names the case and says "This action cannot be
> undone"; **Remove** no longer names a permanent action on a case. Verified on copies of the
> Windows case and a receiver case at 1440×900 and 375×812: opening, closing,
> and deleting a copy, and the receiver's paused binding after a close, show no
> "service case", "Deactivate", or "Remove".

**Before the fix:**

- "Service case", "active service case", and "Deactivate service case" are
  internal concepts shown to analysts.
- **Remove from case** means *dismiss* in Case view, while removing a case on
  the setup page permanently deletes it.
- The docs call the disposition "Dismissed".

**Fix:**

- Use "case", "open case", and "close case".
- Use **Dismiss** for the disposition.
- Reserve "Delete" for permanent removal.

### Low

| # | Issue | Suggestion |
|---|---|---|
| L1 | **Fixed:** headers now use the default cursor; rows keep the pointer. Previously, column headers showed a pointer cursor but did not sort. | Header-click sorting remains a possible enhancement. |
| L2 | **Fixed:** each chip has a 24 px × that clears only its filter, in the panel's state. The range chip's × works like Clear Selection, and Back restores the range. Saved exclusions keep no × because the panel removes them one at a time. Previously, only the reset control cleared the chips, all at once. | Chips behind **+N**, and the no-results list of active filters, have no ×. |
| L3 | **Fixed:** when the service runs without a listener (`--ingest-listen`), the Network receiver tab opens **Setup details** with the enable instructions, and keeps the analyst's choice once they collapse or open it. Previously, the instructions were hidden behind a collapsed **Setup details**. | — |
| L4 | **Fixed:** **Switch case…** in the header's case menu lists the other cases, the most recently opened first, says what switching stops as **Close case…** does, and closes this case and opens the chosen one in one step; a case that does not open lands on **Open case** with the reason. The **Open case** list is part of the page, with a search (case, host, file) and **Sort by** (last opened, name, created, records), and every card shows records, hosts, created, and last opened, in UTC. Previously, switching required **Close case…** (formerly **Deactivate**), then reopening; the list had no search, and on `fe790ff5` it still scrolled inside the page, had no sort, did not show last-opened, annotation, or AI-run state, and led with assessment coverage for some cases and timeline points for others. | Annotation and AI-run state is not on the cards: reading it means opening two SQLite files per case on every list load (5–30 ms per case on the review copies), and the older annotation schema has no `ai_assessments` table. |
| L5 | **Fixed:** the times outside the Timeline table read in UTC and name the zone, as the Timeline does: a run's start, end, and trace times in Agents, the storage and receiver times in Operations, the received-scan times, and the Case view's days. Previously, Agents showed `28/08/2026, 11:13:16` in local time without a zone, and so did Operations (`Storage measured 11 Nov 2026, 21:15:09`). | The Open case list's import times follow with L4. |
| L6 | **Fixed:** Settings deletes human tags from its own red **Danger zone** tab, which says what is deleted and kept and that it cannot be undone; an in-app dialog names the count ("3 human tags on 2 tag names will be deleted"). **Reset time window** clears the minimum date and the future days buffer, says that Save Settings applies it, and Cancel now discards it. Previously, **Clear human tags** sat in the General tab next to the time settings with a browser dialog, and **Show All** only cleared two fields until Save. | At 375 px, Settings' vertical tab list leaves about 175 px for a tab, so Shortcuts, Connect AI and Danger zone scroll sideways by up to 28 px; stack the tabs on narrow screens. |
| L7 | **Fixed:** touch screens no longer show the keyboard-shortcut bar. Below 768 px the histogram folds behind **Show chart**, which the browser remembers, so on the single-host Windows case at 375×812 the table starts 202 px down instead of 576 px; the table scrolls sideways instead of cutting off its columns; and on touch screens the histogram's controls are at least 24 px. Previously, the keyboard-shortcut bar appeared on touch devices (`pointer: coarse`) until the third visit; it was 444 px wide in a 375 px viewport and covered about 115 px of the table. The table started 657 px down the 812 px screen. 33 of 51 visible controls were smaller than 24 px. | Still under 24 px at 375×812: the evidence-scope buttons above the table, and the column resize handles, which only a mouse or the keyboard can move; with the chart shown, also its bars and its height handle. |
| L8 | **Fixed:** a host name too long for the Host column shortens the words it shares with another host of the case first (`wi…19-col-1`), and its tooltip names it in full. Previously, the Host column truncated at the end ("EC2AMAZ-DD…") although the hosts share a prefix. | The Hosts filter and the host breakdown legend still truncate at the end; they have room for most names. |
| L9 | **Fixed:** the setup header shows only the logo and version, since the page names itself below it. Its eyebrow says **Investigation workspace** whether or not a case is open; with a case open it said **Service operations**, which is not the header's **Operations** view. Previously, the **Workspace** header badge looked like a button but was static. | None. |
| L10 | **Fixed:** a range that does not cover whole UTC days shows its times, for example `2026-08-03 18:34 → 19:34 UTC`. Previously, the range chip showed only dates (`2026-08-03 → 2026-08-03`) for a 1-hour window. | None. |
| L11 | **Fixed:** the Time Kind facet, its filter chip, and the inspector name a time kind by label (**Image accessed**, **Event time (native)**) with the stored value on hover, and `LASTRUN` and `LAST_RUN` are one **Last run** entry, with one count, that filters on both. Previously, the facet showed the raw identifiers and listed the two spellings separately. | The Timeline's Time Kind column and the Case view's points still show the stored value. |

## Suggested order

Every finding in this review is fixed: H5 in #89, H1 and L1 in #283 (which
added this review), H3 in #289, H4 in #290, H2 and M5 in #291, M2 in #292, M3
in #293, M1 and M8's Case view part in #294, the rest of M8 in #295, M6 in
#296, M7 in #297, M4 in #298 and #299, L2 and L10 in #301, L4 and L9 in #302,
L3 and L6 in #303, L5 and L11 in #304, and L7 and L8 in #300. Follow-ups are
listed in those PRs. Eleven of them are fixed in #338 (merging and renaming
tags), #339 (host and object-type colours, and THOR's level on the Overview)
and #340 (five small fixes); #301's follow-up about the filter chips at 375 px
was already fixed by #300.

## Side note

The committed embedded bundle (`internal/server/static/`) was last updated in
`c9f90482`, and none of the 209 commits up to `778faf4f` rebuilt it. A plain
`go build` therefore ships that older frontend. `make build` regenerates the
bundle.

**Resolved:** the bundle is no longer committed; `make build` builds it into an
ignored directory, and a plain `go build` serves a placeholder page instead.
