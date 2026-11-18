import { Badge, Tooltip } from '@mantine/core';
import { IconDeviceDesktop, IconServer2 } from '@tabler/icons-react';
import { PROFILES, type ServiceProfile } from '../utils/profile';

interface ProfileBadgeProps {
  profile: ServiceProfile;
  size?: 'xs' | 'sm' | 'md';
}

// ProfileBadge names the profile this THOR Lens runs in, in the profile's
// color. It sits next to the logo on every page.
export function ProfileBadge({ profile, size = 'sm' }: ProfileBadgeProps) {
  const { label, color, description } = PROFILES[profile];
  const Icon = profile === 'service' ? IconServer2 : IconDeviceDesktop;
  return (
    <Tooltip label={description} withArrow multiline maw={280}>
      <Badge
        variant="light"
        color={color}
        size={size}
        leftSection={<Icon size={size === 'xs' ? 11 : 13} aria-hidden="true" />}
        aria-label={description}
        data-profile={profile}
        style={{ flexShrink: 0, cursor: 'default' }}
      >
        {label}
      </Badge>
    </Tooltip>
  );
}
