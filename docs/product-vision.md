# THOR Lens: Product Vision and Investigative Value

## The short version

THOR Lens turns a large THOR audit trail into an evidence-driven investigation.
Instead of presenting only a list of alerts, it places the available evidence on
an interactive timeline, uses THOR scores to focus attention, and lets human
analysts and bounded AI workers follow relationships into the surrounding
low-score evidence.

The goal is not merely to find the loudest alert. The goal is to reconstruct what
happened, understand which events belong together, discover relevant activity
that a conventional report may not show, and leave behind a reviewable record of
how the investigation reached its conclusions.

## What THOR Lens is supposed to do

THOR Lens is a local forensic timeline viewer and investigation workspace for
THOR audit data. It is designed to:

- Import THOR v11 audit trail JSONL and standard THOR JSON logs, including data
  from multiple files or hosts in one case.
- Preserve each imported source record with its normalized events while turning
  each useful timestamp into a timeline row. The original external log remains
  authoritative and is not copied into the case as a standalone source file.
- Make very large cases explorable through time ranges, histograms, scores,
  object types, hosts, searches, relationships, and explicit untimed-evidence
  handling.
- Keep analyst work such as tags, comments, bookmarks, selections, and
  exclusions and case dispositions separate from the immutable timeline
  evidence.
- Give AI workers controlled access to case evidence so they can perform
  repeatable investigation missions and record their results for human review.

In practical terms, THOR Lens should help an investigator answer five questions:

1. What happened?
2. When did it happen, and in what order?
3. Which artifacts and activities are connected?
4. What deserves attention first?
5. What evidence supports the final assessment?

## Why a complete audit trail is powerful in a timeline

A conventional security report is intentionally selective. It highlights what
crossed its reporting threshold. That is useful for triage, but an incident is a
sequence of actions rather than a collection of isolated alerts. The audit trail
contains the surrounding evidence needed to reconstruct more of that sequence.

Putting that evidence on a timeline is especially valuable because it:

- **Turns artifacts into a story.** A suspicious file, process, registry value,
  service, task, or log line becomes much more meaningful when its place in the
  sequence is visible.
- **Reveals cause-and-effect candidates.** Events immediately before and after a
  strong finding can expose preparation, execution, persistence, discovery,
  lateral movement, or cleanup activity.
- **Connects different evidence types.** A file creation, process start, command
  line, configuration change, and log entry may look unrelated in separate
  report sections but form a coherent chain in time.
- **Keeps quiet evidence available.** Low-score and unscored objects remain
  searchable even when they would not appear as findings in a standard report.
- **Supports precise scoping.** Investigators can narrow a case to a burst of
  activity and then expand outward only as the evidence requires.
- **Preserves forensic accountability.** Normalized events remain connected to
  their reasons, references, source fields, and raw imported record, allowing an
  analyst to check the interpretation against the underlying evidence.

Here, “complete” means the complete THOR audit trail supplied by file import or
accepted through live network reception. It does not mean that THOR observed
every operating-system event, nor that the audit trail replaces memory, disk,
network, EDR, or other forensic data sources. A receiving or incomplete scan can
provide valid positive evidence, but absence from that scan is never negative
evidence. THOR Lens makes the available THOR evidence more complete as an
investigation experience; it does not invent evidence that was never collected.

## Why scores make the timeline more useful

A large audit trail can contain hundreds of thousands of events. Treating every
event as equally urgent would bury an investigator in data. THOR scores provide
an initial ranking that turns the timeline into a map of investigative priority.

In the timeline, scores help an analyst:

- See where strong signals concentrate in time.
- Start from high-value anchors instead of reading events chronologically from
  the beginning.
- Compare a spike of high-score evidence with the lower-score activity around it.
- Distinguish a repeated signal from several independent findings.
- Spend limited investigation time where it is most likely to change the
  outcome.

The score is a prioritization signal, not a probability and not a verdict. A high
score does not prove maliciousness, and a low score does not prove innocence.
The score answers “where should I look first?” The timeline and the underlying
evidence help answer “what actually happened?”

This creates a useful investigation loop:

1. Use high scores to find promising starting points.
2. Inspect their timeline and relationship context.
3. Group duplicate or related events into actual findings.
4. Follow concrete pivots into quieter evidence.
5. Record only conclusions that the evidence supports.

That loop helps achieve the real goal: a defensible reconstruction of the
incident rather than a longer alert list.

## Why AI workers should assess findings scored 60 or higher

Events at or above a score of 60 are strong starting points for automated
pre-triage. They are important enough to deserve attention, but there may still
be too many for a human to review individually. Several high-score events may
also be different timestamps or perspectives on the same underlying object or
activity.

A bounded AI worker can help by:

- Deduplicating related events and identifying distinct findings.
- Summarizing why a finding fired without forcing the analyst to read every raw
  record first.
- Assessing the available context with one of four verdicts: `malicious`,
  `suspicious`, `benign`, or `unknown`. Expected, routine, authorized, and
  false-positive context is rationale for a benign verdict rather than another
  classification dimension.
- Selecting the most useful files, processes, users, paths, hashes, services,
  tasks, references, and time windows as investigation pivots.
- Adding concise tags, comments, or bookmarks to the few events that best
  represent the finding.
- Applying the same review method across large cases while stopping branches
  that are repetitive, routine, or unsupported.

This is valuable because it converts a queue of high-score events into a smaller
set of explained, prioritized findings. The human analyst can begin with the
worker's evidence-backed shortlist and verify the source data instead of
repeating the first-pass triage manually.

AI review must remain conservative and reviewable. A correct worker outcome can
be “no annotation.” Workers should use bounded missions, preserve provenance,
avoid inventing relationships, and leave the final decision with the human
investigator.

## Why AI workers should also review signals below 60 and below 40

This is where the complete audit trail becomes much more than a richer report.

Attack chains are rarely made only of high-score actions. They often include
ordinary tools and individually weak events: a process start, a file write, a
command in a log, a service change, a remote-access configuration file, a user
lookup, or activity performed with a legitimate system binary. Each event may
score below 60—or even below 40 and therefore remain outside a standard THOR
report—while still being important to the incident.

THOR Lens calls the deliberate investigation of this area the **score shadow**.
The worker starts from a strong, distinct finding and searches the quieter
evidence for concrete relationships. Useful relationships can include:

- Direct THOR references or the same underlying object.
- Parent/child process relationships.
- A shared rare path, hash, URL, user, service, task, registry location, or other
  specific entity.
- A shared source log and meaningful neighboring line positions.
- Close timing supported by another relationship.
- A different object type that completes the same behavioral chain.

This approach can reveal:

- The action that prepared a high-score event.
- The command or process that caused it.
- Follow-on discovery, persistence, remote access, payload execution, or cleanup.
- Related activity that was observable in the audit trail but not reportable on
  its own.
- Repeated low-signal patterns that may justify a new detection or a change to an
  existing rule.

The important distinction is that low-score review is **correlation**, not
promotion by association. Being near a high-score event in time is not enough.
A search match is not proof. The worker should elevate or annotate a quiet event
only when case evidence establishes a concrete relationship and the activity is
independently meaningful.

Used this way, AI does not simply assign a second opinion to THOR's score. It
examines combinations and relationships that no single object-level score can
fully express. This can uncover previously unreported steps in an attack and can
surface candidates for genuinely new threat knowledge without pretending that
every unusual event is a new threat.

## Additional reasons THOR Lens is valuable

### It can reduce false positives as well as find more threats

Context can weaken a finding as easily as it can strengthen one. Surrounding
evidence may show that a high-score artifact belongs to an approved tool,
administrator activity, software deployment, or a recurring known pattern.
Stopping those branches is a valuable result because it protects analyst time.
A decisive highest-confidence benign assessment moves an unannotated item
scored below 60 into the reversible **AI-cleared** lane instead of leaving it
in the default actionable queue; from score 60, THOR's Warning band, it waits
in **Needs review** for the analyst. Any harmful assessment outweighs a benign
one, and unknown or low-confidence leading results remain visible in
**Needs review**. A human dismissal is a separate authoritative decision and always
takes precedence over AI review.

### It supports attack-chain reconstruction

Individual detections answer “what matched?” A correlated timeline can answer
“how did the activity unfold?” That distinction is essential for containment,
scope assessment, remediation, and explaining the incident to others.

### It creates a detection-engineering feedback loop

Low-score events repeatedly found in confirmed incidents are excellent candidates
for new rules, adjusted scores, new correlations, or better audit collection.
False-positive patterns can likewise improve exclusions and tuning. Each case
can make the next investigation better.

### It separates evidence from interpretation

The timeline evidence remains immutable while analyst annotations, human
dispositions, and structured AI assessments stay mutable and attributable.
Investigators can revise conclusions without rewriting imported or received
evidence, compare interpretations, and return to the raw record and supporting
event references when an assessment is challenged.

### It creates institutional memory

Tags, comments, bookmarks, selections, case dispositions, structured verdicts,
worker runs, and concise evidence-backed explanations preserve more than the
final conclusion. They preserve why an event mattered, which evidence supported
it, and how it related to the case, making handoffs, peer review, training, and
later re-investigation much easier.

### It scales scarce human expertise

AI workers can perform consistent first-pass review and targeted correlation
across a large case. This does not replace forensic judgment. It reserves that
judgment for ambiguous, high-impact decisions while automating repetitive
search, grouping, and documentation work.

### It is local and evidence-centered

THOR Lens can keep the case and investigation interface local. Choosing an
external model creates a separate data-processing boundary that must be
configured deliberately: a cloud provider is used only after an operator enables
and selects it, and the redaction settings can mask hostnames, user names, paths,
and IP addresses before evidence is sent. This makes the boundary visible rather
than treating sensitive forensic evidence like ordinary application telemetry.

### It makes investigations repeatable

Stable event identities, saved annotations, explicit scenario goals, bounded
worker runs, and preserved source records make it possible to repeat or audit an
investigation method. Repeatability is important both for operational quality
and for trust in AI-assisted conclusions.

## Guiding principles

THOR Lens is most useful when it follows a few strict principles:

1. **Evidence before inference.** Every conclusion must be traceable to case
   data.
2. **Scores rank attention; they do not decide truth.** High and low scores both
   require context.
3. **Relationships matter more than proximity.** Events that merely occurred
   near each other are not automatically connected.
4. **Insight matters more than annotation volume.** A small number of defensible
   findings is better than hundreds of speculative tags.
5. **No-finding outcomes are valid.** Neither humans nor workers should be
   pressured to manufacture suspiciousness.
6. **Automation must be bounded and reviewable.** Workers need explicit goals,
   resource limits, provenance, and human oversight.
7. **The raw evidence remains authoritative.** Summaries and AI assessments help
   navigate the case, but they never replace the source record.

## The core idea

THOR already provides the detection knowledge. The audit trail provides the
surrounding evidence. THOR Lens brings them together in time, uses scores to
focus attention, and uses careful human and AI correlation to explore what lies
between and below the alerts.

That combination turns isolated detections into an understandable incident,
quiet evidence into potential investigative value, and an analyst's conclusions
into a transparent forensic record.
