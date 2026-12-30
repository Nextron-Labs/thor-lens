// The guided tours: what a new user is told about a section the first time
// it is shown. A tour is data. Each step names the place it points at, and an
// element takes that place with tourAnchor(), so that a step depends on
// neither a class name nor a text. A step whose place is not on screen (an
// empty case, a workstation without a receiver, a narrow window) is left out,
// so that no step needs to know the mode THOR Lens runs in.

// The places a step can point at.
export const TOUR_ANCHORS = [
  'toolbar',
  'statusbar',
  'start-tasks',
  'start-receiver',
  'start-import',
  'start-mode',
  'timeline-histogram',
  'timeline-filters',
  'timeline-table',
  'timeline-shortcuts',
  'details-related',
  'details-tabs',
  'details-annotate',
  'reason-mute',
  'muted-rules',
  'case-lanes',
  'case-filters',
  'case-actions',
  'system-picker',
  'system-sections',
  'system-tools',
  'system-rows',
  'rules-tools',
  'rules-list',
  'rules-head',
  'rules-mute',
  'rules-tabs',
  'agents-sections',
  'agents-configure',
  'agents-start',
  'operations-sections',
  'operations-connect',
  'operations-summary',
  'live-map',
  'live-detail',
  'live-legend',
] as const;

export type TourAnchor = typeof TOUR_ANCHORS[number];

// The attribute that marks an element as a place: <Box {...tourAnchor('toolbar')}>.
export function tourAnchor(name: TourAnchor): { 'data-tour': TourAnchor } {
  return { 'data-tour': name };
}

// What the window shows: the start page or one view of the open case.
export type TourView = 'start' | 'timeline' | 'case' | 'system' | 'rules' | 'agents' | 'operations';

export type TourId = TourView | 'details' | 'muted-rules' | 'live';

// Where the explanation stands beside its place, when there is room.
export type TourSide = 'top' | 'bottom' | 'left' | 'right';

export interface TourStep {
  anchor: TourAnchor;
  title: string;
  text: string;
  side?: TourSide;
}

export interface Tour {
  id: TourId;
  // What the explanation is headed with: "Timeline tour".
  name: string;
  // Raised when the section changed so much that its tour is shown again.
  version: number;
  // The views the tour belongs to. The tour of a view names that view alone.
  // The tour of a part that opens later, such as the details of an event,
  // names every view the part opens in, and starts when the part appears.
  views: TourView[];
  // The place that has to be on screen for the tour to start by itself. Left
  // out, any place of its steps does. A tour that also points at something
  // every view shows, such as the status bar, names the place of its part.
  startsAt?: TourAnchor;
  steps: TourStep[];
}

// The two steps about the window's frame, which every view of a case shares.
// The first tour that reaches one shows it; later tours leave it out, and a
// tour started with "Tour" shows both again.
export const FRAME_STEPS: { first: TourStep; last: TourStep } = {
  first: {
    anchor: 'toolbar',
    title: 'Six views of one case',
    text: 'Timeline lists every event. Case holds what was assessed or marked. System rebuilds one host. '
      + 'Rules shows what each rule matched. Agents runs AI investigations. Operations shows the service. '
      + 'The menu on the right switches or closes the case.',
    side: 'bottom',
  },
  last: {
    anchor: 'statusbar',
    title: 'Status bar',
    text: 'Names the open case and says whether MCP serves it, in every view. “Muted rules” opens the rules of THOR '
      + 'that do not count in this case. “Tour” on the right shows the tour of the current view again.',
    side: 'top',
  },
};

export const TOURS: Tour[] = [
  {
    id: 'start',
    name: 'Start page',
    version: 1,
    views: ['start'],
    steps: [
      {
        anchor: 'start-tasks',
        title: 'Where a case begins',
        text: 'Import logs turns THOR logs into a new case. Open case continues a stored one. '
          + 'Connect AI shows how an AI client reaches this THOR Lens over MCP.',
        side: 'right',
      },
      {
        anchor: 'start-receiver',
        title: 'Network receiver',
        text: 'THOR on other systems sends its scans here while they run. The receiver’s address, its state and the received scans are on this page.',
        side: 'right',
      },
      {
        anchor: 'start-import',
        title: 'Import a log',
        text: 'Choose or drop a THOR audit trail or JSON log, plain or compressed. Several files, also of different hosts, become one case. '
          + 'Name the case, then start the import below.',
        side: 'bottom',
      },
      {
        anchor: 'start-mode',
        title: 'Mode',
        text: 'Says who reaches this THOR Lens, whether it asks for a sign-in and how evidence arrives. '
          + '“About this mode” explains what a workstation and a service are.',
        side: 'right',
      },
      {
        anchor: 'statusbar',
        title: 'Status bar',
        text: 'Says whether MCP is ready and which case is open, whatever the page shows. '
          + '“Tour” on the right shows this tour again.',
        side: 'top',
      },
    ],
  },
  {
    id: 'timeline',
    name: 'Timeline',
    version: 1,
    views: ['timeline'],
    steps: [
      {
        anchor: 'timeline-histogram',
        title: 'Evidence over time',
        text: 'Each bar is a span of time: its height is the number of events, its colour the highest score. '
          + 'Drag across bars to keep only that range. The presets below jump to the last days or the whole case.',
        side: 'bottom',
      },
      {
        anchor: 'timeline-filters',
        title: 'Filters',
        text: 'Search, object types, kinds of time and a minimum score narrow the table and the histogram together. '
          + '“Show only” keeps what you or an AI bookmarked, tagged or commented.',
        side: 'right',
      },
      {
        anchor: 'timeline-table',
        title: 'Evidence table',
        text: 'One row per event and time, the highest score first. Click a row to open its details. '
          + 'Right-click it to bookmark, tag or exclude it, or to copy its entity.',
        side: 'left',
      },
      {
        anchor: 'timeline-shortcuts',
        title: 'Keyboard',
        text: 'j and k move through the rows, b bookmarks, t tags and / searches. This bar lists the shortcuts and folds to an icon.',
        side: 'top',
      },
    ],
  },
  {
    id: 'details',
    name: 'Evidence details',
    version: 1,
    views: ['timeline', 'case', 'system', 'rules'],
    steps: [
      {
        anchor: 'details-related',
        title: 'From this event to its surroundings',
        text: 'Location, ±30 min and Entity show the events near this one in the Timeline. '
          + 'System opens its place in the process, file or registry tree. Investigate lets an AI agent look into it.',
        side: 'left',
      },
      {
        anchor: 'details-tabs',
        title: 'What THOR logged',
        text: 'Overview has the main facts. Reasons has the rules that matched with their scores, and mutes a rule that only makes noise. '
          + 'Subject has the fields of the object, Raw JSON the record as THOR wrote it, Comments the notes of analysts and AI.',
        side: 'left',
      },
      {
        anchor: 'details-annotate',
        title: 'Mark the event',
        text: 'Add a tag, set a bookmark or give a verdict here. What you mark appears in the Case view.',
        side: 'left',
      },
    ],
  },
  {
    // Starts with the first finding that is shown, in the Reasons tab.
    id: 'muted-rules',
    name: 'Muted rules',
    version: 2,
    views: ['timeline', 'case', 'system', 'rules'],
    startsAt: 'reason-mute',
    steps: [
      {
        anchor: 'reason-mute',
        title: 'Mute a noisy rule',
        text: 'A rule that only makes noise in this case? “Mute this rule” leaves it out of the scores of the whole case '
          + 'or of this host. Every event keeps the finding, and no row disappears. “Rules view” shows every object the rule matched.',
        side: 'left',
      },
      {
        anchor: 'muted-rules',
        title: 'The muted rules',
        text: 'Down here, in every view: how many rules are muted. A click shows them in the Rules view, '
          + 'where each can count again and the whole list can be paused.',
        side: 'top',
      },
    ],
  },
  {
    id: 'case',
    name: 'Case',
    version: 1,
    views: ['case'],
    steps: [
      {
        anchor: 'case-lanes',
        title: 'Four lanes',
        text: 'Actionable holds what you marked and what an AI assessed as malicious or suspicious. '
          + 'Needs review, AI-cleared and Dismissed hold the other assessed events.',
        side: 'bottom',
      },
      {
        anchor: 'case-filters',
        title: 'Narrow a lane',
        text: 'Search the lane, set a minimum score, and keep assessments, comments, tags or bookmarks, of analysts or of AI. '
          + 'Order the items by time or by score.',
        side: 'bottom',
      },
      {
        anchor: 'case-actions',
        title: 'Layout and export',
        text: 'Show the items as a compact list or as cards. Export writes the lane as CSV or as printable HTML. '
          + 'A verdict is given on an item: from its menu, or with the keys 1 to 9.',
        side: 'bottom',
      },
    ],
  },
  {
    id: 'system',
    name: 'System',
    version: 1,
    views: ['system'],
    steps: [
      {
        anchor: 'system-picker',
        title: 'One system at a time',
        text: 'The view shows one scanned system of the case. With several systems, choose one here. It opens on the one with the highest score.',
        side: 'bottom',
      },
      {
        anchor: 'system-sections',
        title: 'Trees and lists',
        text: 'Processes, File system and Registry are trees. Below them are lists, such as services, scheduled tasks, '
          + 'network connections and users, each with the number of its objects.',
        side: 'right',
      },
      {
        anchor: 'system-tools',
        title: 'Filter and minimum score',
        text: 'Filter the section by name or path. Min score keeps what has that score or a higher one, in a tree together with its parents.',
        side: 'bottom',
      },
      {
        anchor: 'system-rows',
        title: 'Open an entry',
        text: 'Click an entry to open its details, where it is tagged and commented as in the Timeline. '
          + 'An account leads to what is that account’s: its processes, files and sessions.',
        side: 'left',
      },
    ],
  },
  {
    id: 'rules',
    name: 'Rules',
    version: 1,
    views: ['rules'],
    steps: [
      {
        anchor: 'rules-list',
        title: 'Every rule, the noisiest first',
        text: 'Every rule and heuristic that gave an object a score, the one that matched most objects first. '
          + 'Filter by name or kind, order by score, or keep the muted rules. The number is the rule’s objects.',
        side: 'right',
      },
      {
        anchor: 'rules-head',
        title: 'One rule',
        text: 'Its score, its objects by THOR’s score, and how many of them it alone matched. '
          + 'A rule that alone matched many objects is often noise.',
        side: 'bottom',
      },
      {
        anchor: 'rules-mute',
        title: 'Know what a mute does',
        text: 'Before you mute, the line says how many objects would lose their score and why others keep one. '
          + 'A warning names Alerts and Warnings that would lose theirs. With several hosts, mute the rule on one host alone.',
        side: 'bottom',
      },
      {
        anchor: 'rules-tabs',
        title: 'Objects, places, neighbours',
        text: 'Objects lists what the rule matched; a click opens the details. Where groups the objects by folder, '
          + 'host and type. Also matched names the other rules on the same objects, and About the rule what THOR says about it.',
        side: 'bottom',
      },
      {
        anchor: 'rules-tools',
        title: 'One host, and the muted rules',
        text: 'In a case of several hosts, narrow the view to one: the rules, their objects and the counts are that host’s. '
          + 'Switch off Apply the muted rules to see THOR’s own scores while the list is kept.',
        side: 'bottom',
      },
    ],
  },
  {
    id: 'agents',
    name: 'Agents',
    version: 1,
    views: ['agents'],
    steps: [
      {
        anchor: 'agents-sections',
        title: 'Runs and scenarios',
        text: 'Active, Finished and All list the AI runs of this case with their outcome and trace. '
          + 'Scenarios lists what an agent can be asked to do.',
        side: 'right',
      },
      {
        anchor: 'agents-configure',
        title: 'The model',
        text: 'Configure LLM sets the model provider and the model the agents work with.',
        side: 'bottom',
      },
      {
        anchor: 'agents-start',
        title: 'Start a run',
        text: 'Start Agent shows the limits and a cost guide of each scenario before anything runs. '
          + 'A run tags and comments events under its own name, and what it wrote can be rolled back.',
        side: 'bottom',
      },
    ],
  },
  {
    id: 'operations',
    name: 'Operations',
    version: 1,
    views: ['operations'],
    steps: [
      {
        anchor: 'operations-sections',
        title: 'The service and the open case',
        text: 'Overview says where to connect and how large the case is. Connect AI leads through the setup of an MCP client. '
          + 'A case received over the network adds its scans and a live view.',
        side: 'right',
      },
      {
        anchor: 'operations-connect',
        title: 'Where to connect',
        text: 'The MCP endpoint for AI clients with its state, and in a service the address THOR sends scans to. '
          + 'Copy an address here. Details opens the figures.',
        side: 'bottom',
      },
      {
        anchor: 'operations-summary',
        title: 'The case in figures',
        text: 'Storage, source records, timeline points and hosts of the open case. Below them is the free space of its volume.',
        side: 'top',
      },
    ],
  },
  {
    id: 'live',
    name: 'Live view',
    version: 1,
    views: ['operations'],
    steps: [
      {
        anchor: 'live-map',
        title: 'Hosts around the service',
        text: 'THOR Lens is in the middle, and every host that sent a scan stands around it. '
          + 'A host’s line shows whether its records arrive right now. Select a host for the details of its scan.',
        side: 'top',
      },
      {
        anchor: 'live-detail',
        title: 'Cards or names',
        text: 'Details shows each host as a card with its state, its module and how far its scan is. Names only has room for more hosts.',
        side: 'bottom',
      },
      {
        anchor: 'live-legend',
        title: 'What a line means',
        text: 'Sending, connected and quiet, no data, error and complete: the legend names the states of a link.',
        side: 'top',
      },
    ],
  },
];

// The tours a view can show, its own first.
export function toursOfView(view: TourView): Tour[] {
  return TOURS.filter((tour) => tour.views.includes(view))
    .sort((a, b) => Number(b.id === view) - Number(a.id === view));
}
