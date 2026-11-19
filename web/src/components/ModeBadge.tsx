import { Badge, Tooltip } from '@mantine/core';
import { IconDeviceDesktop, IconServer2 } from '@tabler/icons-react';
import { OPERATING_MODES, type OperatingMode } from '../utils/operatingMode';

interface ModeBadgeProps {
  mode: OperatingMode;
  size?: 'xs' | 'sm' | 'md';
}

// ModeBadge names the mode this THOR Lens runs in, in the mode's
// color. It sits next to the logo on every page.
export function ModeBadge({ mode, size = 'sm' }: ModeBadgeProps) {
  const { label, color, description } = OPERATING_MODES[mode];
  const Icon = mode === 'service' ? IconServer2 : IconDeviceDesktop;
  return (
    <Tooltip label={description} withArrow multiline maw={280}>
      <Badge
        variant="light"
        color={color}
        size={size}
        leftSection={<Icon size={size === 'xs' ? 11 : 13} aria-hidden="true" />}
        aria-label={description}
        data-mode={mode}
        style={{ flexShrink: 0, cursor: 'default' }}
      >
        {label}
      </Badge>
    </Tooltip>
  );
}
