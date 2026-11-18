import { createContext, useContext } from 'react';
import type { ServiceProfile } from './profile';

// The profile this THOR Lens runs in. It follows from how the service was
// started and does not change while it runs, so the root component reads it
// once from the app state and every page takes it from here.
export const ProfileContext = createContext<ServiceProfile>('workstation');

export function useProfile(): ServiceProfile {
  return useContext(ProfileContext);
}
