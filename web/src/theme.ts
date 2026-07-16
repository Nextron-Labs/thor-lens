import { createTheme, type MantineColorsTuple } from '@mantine/core';

const signalBlue: MantineColorsTuple = [
  '#e8f3ff',
  '#cfe4fb',
  '#9ec8f4',
  '#6ba9eb',
  '#428fe4',
  '#2579d6',
  '#1b61ad',
  '#174d88',
  '#153f6d',
  '#102b49',
];

const evidenceGreen: MantineColorsTuple = [
  '#e6f7ef',
  '#ccebdc',
  '#9ad7bb',
  '#66bf97',
  '#3baa78',
  '#228f60',
  '#1b724e',
  '#175b40',
  '#134936',
  '#0d3025',
];

const cautionAmber: MantineColorsTuple = [
  '#fff5df',
  '#f8e4b7',
  '#efca80',
  '#e3ad47',
  '#d79625',
  '#bc7c16',
  '#966312',
  '#774f12',
  '#614011',
  '#402a0b',
];

const alertRed: MantineColorsTuple = [
  '#ffe9e8',
  '#f8d0cd',
  '#eda09b',
  '#df6d66',
  '#d34a42',
  '#bd312b',
  '#962721',
  '#79231f',
  '#631f1c',
  '#421411',
];

const investigationViolet: MantineColorsTuple = [
  '#f1edff',
  '#ded5fb',
  '#bcaaef',
  '#987de2',
  '#7d5ed8',
  '#6848c3',
  '#52379b',
  '#422e7a',
  '#362865',
  '#241a43',
];

export const theme = createTheme({
  primaryColor: 'forensicBlue',
  colors: {
    forensicBlue: signalBlue,
    forensicGreen: evidenceGreen,
    forensicYellow: cautionAmber,
    forensicRed: alertRed,
    forensicPurple: investigationViolet,
    dark: [
      '#f3f5f5',
      '#d9dddf',
      '#a9b0b4',
      '#747d82',
      '#4a5358',
      '#343b3f',
      '#272d30',
      '#1c2123',
      '#141819',
      '#0d1011',
    ],
  },
  fontFamily:
    'Inter, ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif',
  fontFamilyMonospace:
    '"JetBrains Mono", "Fira Code", ui-monospace, SFMono-Regular, Consolas, monospace',
  defaultRadius: 'xs',
  cursorType: 'pointer',
  components: {
    Button: {
      defaultProps: {
        size: 'xs',
      },
      styles: {
        root: {
          letterSpacing: 0,
          fontWeight: 600,
        },
      },
    },
    TextInput: {
      defaultProps: {
        size: 'xs',
      },
    },
    Select: {
      defaultProps: {
        size: 'xs',
      },
    },
    Checkbox: {
      defaultProps: {
        size: 'xs',
      },
    },
    Table: {
      defaultProps: {
        highlightOnHover: true,
        withTableBorder: false,
        withColumnBorders: false,
      },
    },
    Modal: {
      defaultProps: {
        centered: true,
        overlayProps: {
          backgroundOpacity: 0.78,
          blur: 2,
        },
      },
    },
    Tabs: {
      defaultProps: {
        variant: 'default',
      },
    },
  },
});

export const objectTypeColors: Record<string, string> = {
  file: '#4f8fdb',
  process: '#38a169',
  'registry key': '#c08a22',
  'registry value': '#d17a32',
  'Windows service': '#7c5cc4',
  'scheduled task': '#cf4a43',
  'autorun entry': '#b6589a',
  'eventlog entry': '#5a9fcf',
  'AmCache entry': '#54a475',
  'shim cache entry': '#b97f41',
  'shellbag entry': '#d0665f',
  'SRUM Resource Usage Entry': '#8b73cf',
  'jump list entry': '#74a6c8',
  'web page visit': '#3f9faf',
  'web download': '#4f9f6f',
};

export function getObjectTypeColor(type: string): string {
  return objectTypeColors[type] || '#65758b';
}
