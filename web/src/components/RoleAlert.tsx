import { forwardRef } from 'react';
import { Alert, type AlertProps } from '@mantine/core';

// Mantine's Alert renders role="alert" whatever role it is given, and a
// screen reader reads an alert at once, interrupting the user. This Alert
// renders the role it is given, such as "status" for a notice that is read
// when the user is idle.
export const RoleAlert = forwardRef<HTMLDivElement, AlertProps>(function RoleAlert(
  { role = 'alert', ...props },
  ref,
) {
  return <Alert ref={ref} {...props} renderRoot={(rootProps) => <div {...rootProps} role={role} />} />;
});
