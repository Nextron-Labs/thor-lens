# Visual consistency review

A review of the web UI against the existing design system (Mantine theme in
[`web/src/theme.ts`](../../web/src/theme.ts): dark palette, `xs` control scale,
2 px default radius), the Gestalt principles of proximity and similarity, and
IBM Carbon's type, spacing, and grid guidance. Same-role elements were brought
to the same rules; hierarchy, contrast, density, and behavior were left alone.

## Method

- Rendered the UI from the Vite dev server against scratch copies of two cases
  (a THOR v11 audit sample and a larger imported sample) plus a few human
  tags, bookmarks, and comments. No repository case data was touched.
- Captured views and states with headless Chrome at 1440×900, 820×1180, and
  390×844 (2×): Timeline (filters, detail pane), Case, Agents (config, task,
  scenarios), Operations, Settings, and Setup (Import, Open case, Network
  receiver, Connect AI).
- Measured computed styles per component role (height, font size and weight,
  radius, padding) in every view before and after, so size drift was checked
  numerically rather than by eye.

## Main corrections

| # | Problem (before) | Fix | Where |
|---|---|---|---|
| 1 | Controls of the same role had different heights in one row: header case selector 22 px, Settings icon 22 px, selection arrows 34 px, host-breakdown button 26 px, Case sort/Export 26 px at 14 px type, Agents header buttons 36 px at 14 px type, Operations refresh and bookmark icons 28 px, Remove-case icon 34 px next to a 30 px Open button | All toolbar buttons and icon buttons use the `xs` scale: 30 px, 12 px type. Compact 22 px controls remain only for inline actions inside content | `Header`, `TimelineHistogram`, `CaseView`, `AgentManagementPage`, `ServiceOperationsView`, `DetailPane`, `SetupPage`, `NetworkIngestPanel` |
| 2 | Segmented controls were 34.6 px beside 30 px inputs, so the "View" label sat 3 px above "Bar size" and "Range" | `SegmentedControl` theme override gives 30 px, so labels and controls share a baseline | `theme.ts` |
| 3 | `NumberInput`, `DateInput`, `Textarea`, `MultiSelect`, `Radio`, and `Switch` fell back to 36 px / 14 px while `TextInput`, `Select`, and `Checkbox` were `xs` — mixed in the same forms | Same `xs` default for the whole family; two explicit `size="sm"` overrides removed | `theme.ts`, `SettingsModal` |
| 4 | Settings number field: spinner detached from the field (width set on the input, not the root) | Width moved to the root | `SettingsModal` |
| 5 | Operations title 26 px / 700 against Agent Management's 18 px / 600; page inset 20 px against 16 px elsewhere | Title and gutter match the other pages | `ServiceOperationsView` |
| 6 | Table summary chips clipped mid-word when the detail pane narrowed the table ("3,452 assess", "142 no timelir") | Chips wrap onto a second row instead of being cut off | `EvidenceScopeBar` |
| 7 | Evidence Snapshot grid left empty cells; long `Entity` paths wrapped in a 160 px column and the right edge went ragged | `Entity` spans the row, as `Source` and `Object ID` already do; an odd short field also spans the row | `CaseView` |
| 8 | Network receiver panel: 18 px title and 16 px inset against 22 px and 32 px in the other Setup panels; `compact-sm` 14 px buttons | Title, inset, and elevation match the sibling panels; buttons are `xs` | `NetworkIngestPanel` |
| 9 | Disclosure buttons with `px={0}` put the label against the theme's 1 px ring | Default padding, like other subtle buttons | `SetupPage`, `ConnectAIPanel` |
| 10 | Connect AI fact tiles chose 5 columns by viewport width even inside the narrow Settings modal ("Authentication" touched its tile edge) | Tiles respond to the panel width (container query) | `ConnectAIPanel` |
| 11 | Header case name was clipped without an ellipsis | Ellipsis works, and the label stays centered in the 30 px button | `Header` |
| 12 | Structured table wrapper used the 2 px radius while its sibling panels use 4 px | 4 px | `index.css` |

Control heights by role, from the computed-style audit:

| Role | Before | After |
|---|---|---|
| Buttons in toolbars and page headers | 22, 26, 30, 36 px | 30 px |
| Toolbar icon buttons | 22, 28, 30, 34 px | 30 px |
| Segmented controls | 34.6 px | 30 px |
| Text, number, date, textarea inputs | 30 and 36 px | 30 px |

## Before and after

Each image is labelled BEFORE and AFTER.

1. Timeline header and controls — [`01`](images/01-timeline-controls.png)
2. Table summary bar with the detail pane open — [`02`](images/02-evidence-scope-bar.png)
3. Case toolbar — [`03`](images/03-case-toolbar.png)
4. Operations header — [`04`](images/04-operations-header.png)
5. Agent Management header — [`05`](images/05-agents-header.png)
6. Settings modal — [`06`](images/06-settings-modal.png)
7. Start Agent modal — [`07`](images/07-start-agent-modal.png)
8. Case evidence snapshot — [`08`](images/08-case-snapshot.png)
9. Open case list — [`09`](images/09-setup-open-case.png)
10. Network receiver panel — [`10`](images/10-setup-network-receiver.png)
11. Mobile header (390 px) — [`11`](images/11-mobile-header.png)
12. Timeline at tablet width — [`12`](images/12-timeline-tablet.png)
13. Connect AI inside Settings — [`13`](images/13-connect-ai-in-settings.png)

![Timeline header and controls](images/01-timeline-controls.png)

![Case evidence snapshot](images/08-case-snapshot.png)

## Left unchanged on purpose

- Primary calls to action on Setup ("Import and create case", "Open Timeline")
  stay at 36 px / 14 px as a deliberate larger tier.
- Page-level tabs (Agents, Setup) stay at 14 px; detail-pane tabs stay at 12 px.
- Compact 22 px buttons and 18–22 px icon buttons that sit inside content
  (stat chips, "Related" actions, copy buttons, tag removal).
- The 12 px inset of the Scenarios master/detail panels, which follows the
  other side panels rather than the page gutter.

## Not verified visually

- Agent run cards, AI assessment cards, and the AI-cleared, Needs review, and
  Dismissed Case lanes: the sample data has no agent runs or AI annotations.
- The Network receiver in live states (receiving, finalize and seal review,
  removal dialogs). Only the waiting state was rendered. "Show technical
  settings" was confirmed by computed style (26 → 30 px); "Select cleanup
  candidates", which appears only during seal review, was changed but never
  rendered.
- Import progress, failure, and completion states; the deactivate-service-case
  dialog; context menus, tooltips, popovers (host breakdown, case summary);
  the filter and detail drawers used below 1100 px.
- Hover, pressed, focus, and disabled states.
- The 4 px radius on structured tables (no event in the sample rendered one).
- Multi-host cases (host-breakdown control) and standard (non-audit) logs.
- Browsers other than Chromium, and any light theme (the app is dark-only).

## Noticed but not changed

- At 390 px the keyboard-hint bar overlays the table.
- At roughly 390 px pane width the detail-pane tab strip clips "Raw JSON" next
  to the copy button.

## Build note

The embedded bundle under `internal/server/static` was not rebuilt. Run
`make build` and restart the server to see these changes in the `thorlens`
binary. `npm run lint` and `tsc -b` pass.
