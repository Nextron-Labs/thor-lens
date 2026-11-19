import { useState } from 'react';
import { ActionIcon } from '@mantine/core';
import { IconLogout } from '@tabler/icons-react';
import { signOut } from '../api/client';
import { useTokenAccess } from '../utils/operatingModeContext';

interface SignOutButtonProps {
  size?: number;
  // Called after the service took the cookie back. The default loads the
  // page again, which the service answers with its sign-in page.
  onSignedOut?: () => void;
}

// SignOutButton makes the browser forget the access token: the service takes
// back the cookie of its sign-in page and shows that page again. A THOR Lens
// without an access token has nothing to sign out of and shows no button.
export function SignOutButton({ size = 30, onSignedOut = () => window.location.reload() }: SignOutButtonProps) {
  const tokenAccess = useTokenAccess();
  const [signingOut, setSigningOut] = useState(false);
  const [failed, setFailed] = useState(false);
  if (!tokenAccess) return null;

  const handleSignOut = async () => {
    setSigningOut(true);
    setFailed(false);
    try {
      await signOut();
      onSignedOut();
    } catch {
      setFailed(true);
    } finally {
      setSigningOut(false);
    }
  };

  return (
    <ActionIcon
      variant="subtle"
      color={failed ? 'red' : 'gray'}
      size={size}
      loading={signingOut}
      onClick={() => { void handleSignOut(); }}
      title={failed ? 'Sign out failed. Try again' : 'Sign out: this browser forgets the access token'}
      aria-label={failed ? 'Sign out failed. Try again' : 'Sign out'}
    >
      <IconLogout size={16} aria-hidden="true" />
    </ActionIcon>
  );
}
