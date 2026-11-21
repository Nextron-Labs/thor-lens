// The sections of the Operations view. The address keeps the open one, so
// that a link can lead straight to, say, the client setup.
export type OperationsTab = 'overview' | 'live' | 'scans' | 'senders' | 'connect';

export const OPERATIONS_TABS: readonly OperationsTab[] = ['overview', 'live', 'scans', 'senders', 'connect'];

export const DEFAULT_OPERATIONS_TAB: OperationsTab = 'overview';
