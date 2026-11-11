import { Badge, Button, Group, Loader, Text, Tooltip } from '@mantine/core';

interface DateWindowStatusProps {
  fullCaseRange: boolean;
  from: string | null;
  to: string | null;
  // The case's time range, or null before it is known.
  caseRangeDescription: string | null;
  configuredRangeCountLoading: boolean;
  configuredRangeExcludedCount: number | null;
  error: string | null;
  onReset: () => void;
}

type DateWindowState =
  | { kind: 'none' }
  | { kind: 'full-case' }
  | { kind: 'checking' }
  | { kind: 'outside'; count: number }
  | { kind: 'covered' }
  | { kind: 'failed' }
  | { kind: 'unknown' };

// The scope of the timeline: the full case range, or the configured date
// window that applies while no range is set, and how much of the case lies
// outside it.
function dateWindowState({
  fullCaseRange,
  from,
  to,
  caseRangeDescription,
  configuredRangeCountLoading,
  configuredRangeExcludedCount,
  error,
}: DateWindowStatusProps): DateWindowState {
  if (!caseRangeDescription) return { kind: 'none' };
  if (fullCaseRange) return { kind: 'full-case' };
  if (from || to) return { kind: 'none' };
  if (configuredRangeCountLoading) return { kind: 'checking' };
  if (configuredRangeExcludedCount !== null) {
    return configuredRangeExcludedCount > 0
      ? { kind: 'outside', count: configuredRangeExcludedCount }
      : { kind: 'covered' };
  }
  return error ? { kind: 'failed' } : { kind: 'unknown' };
}

// Says that the axis is fitted to the result, or offers to fit it again after
// Case range showed the whole date window.
export function HistogramFitStatus({
  fittedRange,
  drawnPoints,
  selectedPoints,
  offered,
  onShowCaseRange,
  onFitToResult,
}: {
  // The stretch the axis covers, as dates, or null while it is not fitted.
  fittedRange: string | null;
  drawnPoints: number;
  selectedPoints: number;
  offered: boolean;
  onShowCaseRange: () => void;
  onFitToResult: () => void;
}) {
  if (fittedRange) {
    const held = `${drawnPoints.toLocaleString()} of the ${selectedPoints.toLocaleString()} timeline points of this view`;
    return (
      <Tooltip
        label={`The axis covers ${fittedRange}, the stretch that holds most of the evidence: ${held}. Case range draws the whole configured date window. The table lists every point either way.`}
        withArrow
        multiline
        maw={360}
      >
        <Button
          size="compact-xs"
          className="timeline-touch-target"
          variant="light"
          color="gray"
          onClick={onShowCaseRange}
          aria-label={`Fitted axis, ${fittedRange}, ${held}. Show case range.`}
        >
          Fitted axis · Show case range
        </Button>
      </Tooltip>
    );
  }
  if (!offered) return null;
  return (
    <Tooltip label="Fit the axis to the stretch that holds most of the timeline points of this view" withArrow multiline maw={360}>
      <Button
        size="compact-xs"
        className="timeline-touch-target"
        variant="light"
        color="gray"
        onClick={onFitToResult}
      >
        Fit axis to evidence
      </Button>
    </Tooltip>
  );
}

export function DateWindowStatus(props: DateWindowStatusProps) {
  const { caseRangeDescription, onReset } = props;
  const state = dateWindowState(props);
  switch (state.kind) {
    case 'full-case':
      return (
        <Tooltip label={`Full case range: ${caseRangeDescription}`} withArrow>
          <Badge size="sm" variant="light" color="forensicBlue" tt="none">
            Full case range
          </Badge>
        </Tooltip>
      );
    case 'checking':
      return (
        <Group gap={4} wrap="nowrap" role="status" aria-live="polite">
          <Loader size={10} color="forensicBlue" />
          <Text size="xs" c="dimmed">Checking date-window scope…</Text>
        </Group>
      );
    case 'outside':
      return (
        <Tooltip
          label={`${state.count.toLocaleString()} timeline points lie outside the configured date window. Show the full case range: ${caseRangeDescription}.`}
          withArrow
          multiline
          maw={360}
        >
          <Button
            size="compact-xs"
            className="timeline-touch-target"
            variant="light"
            color="forensicYellow"
            onClick={onReset}
            aria-label={`${state.count.toLocaleString()} timeline points outside the configured date window. Show full case range.`}
          >
            {state.count.toLocaleString()} outside date window · Show full case
          </Button>
        </Tooltip>
      );
    case 'covered':
      return (
        <Tooltip label="All timeline points are inside the configured date window" withArrow>
          <Badge size="sm" variant="outline" color="gray" tt="none">
            Configured window covers full case
          </Badge>
        </Tooltip>
      );
    case 'failed':
      return (
        <Tooltip
          label={`The exact outside-window count is unavailable because the timeline failed to load. Show the full case range: ${caseRangeDescription}.`}
          withArrow
          multiline
          maw={360}
        >
          <Button
            size="compact-xs"
            className="timeline-touch-target"
            variant="light"
            color="forensicYellow"
            onClick={onReset}
          >
            Configured date window · Show full case
          </Button>
        </Tooltip>
      );
    case 'unknown':
      return (
        <Tooltip
          label={`An exact outside-window count is unavailable for the current view. Show the full usable case range: ${caseRangeDescription}.`}
          withArrow
          multiline
          maw={360}
        >
          <Button
            size="compact-xs"
            className="timeline-touch-target"
            variant="light"
            color="forensicYellow"
            onClick={onReset}
            aria-label="Configured date window active. Show full case range."
          >
            Configured date window · Show full case
          </Button>
        </Tooltip>
      );
    case 'none':
      return null;
  }
}
