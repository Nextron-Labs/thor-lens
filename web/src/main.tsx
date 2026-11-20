import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { MantineProvider } from '@mantine/core';
import { DatesProvider } from '@mantine/dates';
import '@mantine/core/styles.css';
import '@mantine/dates/styles.css';
import { cssVariablesResolver, theme } from './theme';
import RootApp from './RootApp';
import { AppErrorBoundary } from './components/AppErrorBoundary';
import './index.css';
// The fonts of the interface, under the SIL Open Font License. Each file
// holds one script (Latin, Cyrillic, Greek, …) at every weight, and a browser
// loads only the scripts a page shows.
import '@fontsource-variable/inter/wght.css';
import '@fontsource-variable/jetbrains-mono/wght.css';

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <MantineProvider theme={theme} cssVariablesResolver={cssVariablesResolver} defaultColorScheme="dark">
      <DatesProvider settings={{ firstDayOfWeek: 1, timezone: 'UTC' }}>
        <AppErrorBoundary>
          <RootApp />
        </AppErrorBoundary>
      </DatesProvider>
    </MantineProvider>
  </StrictMode>
);
