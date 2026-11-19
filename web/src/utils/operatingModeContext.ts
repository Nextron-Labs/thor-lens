import { createContext, useContext } from 'react';
import type { OperatingMode } from './operatingMode';

// The mode this THOR Lens runs in. It follows from how the service was
// started and does not change while it runs, so the root component reads it
// once from the app state and every page takes it from here.
export const OperatingModeContext = createContext<OperatingMode>('workstation');

export function useOperatingMode(): OperatingMode {
  return useContext(OperatingModeContext);
}

// Whether this THOR Lens asks for its access token. A browser then holds the
// cookie of the sign-in page, which the page can give back by signing out.
export const TokenAccessContext = createContext(false);

export function useTokenAccess(): boolean {
  return useContext(TokenAccessContext);
}
