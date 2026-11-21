import { Tooltip } from '@mantine/core';
import { IconDeviceDesktop, IconServer2 } from '@tabler/icons-react';
import { OPERATING_MODES, modeAccent, type OperatingMode } from '../utils/operatingMode';
import './WindowFrame.css';

interface ModeBadgeProps {
  mode: OperatingMode;
}

// ModeBadge names the mode this THOR Lens runs in, with the mode's icon in
// the mode's color. It sits in the toolbar of every page and is no control.
export function ModeBadge({ mode }: ModeBadgeProps) {
  const { label, description } = OPERATING_MODES[mode];
  const Icon = mode === 'service' ? IconServer2 : IconDeviceDesktop;
  return (
    <Tooltip label={description} withArrow multiline maw={280}>
      <span
        className="lens-mode"
        aria-label={description}
        data-mode={mode}
        style={{ '--lens-mode-color': modeAccent(mode) } as React.CSSProperties}
      >
        <Icon size={15} aria-hidden="true" />
        {label}
      </span>
    </Tooltip>
  );
}
