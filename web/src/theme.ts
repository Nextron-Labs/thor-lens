import { createTheme, type MantineColorsTuple } from '@mantine/core';

const signalBlue: MantineColorsTuple = [
  '#e6fbff',
  '#bff5ff',
  '#80ebff',
  '#3ddcff',
  '#12cdf4',
  '#00b8e6',
  '#0094ba',
  '#087392',
  '#0d5269',
  '#073443',
];

const evidenceGreen: MantineColorsTuple = [
  '#efffe8',
  '#d9ffc8',
  '#a9ff82',
  '#74f54b',
  '#42e925',
  '#22d90e',
  '#18ad0c',
  '#16870f',
  '#146615',
  '#0b3d0d',
];

const cautionAmber: MantineColorsTuple = [
  '#fff9db',
  '#fff0a3',
  '#ffe45c',
  '#ffd21f',
  '#ffbd00',
  '#f59b00',
  '#c77700',
  '#985a00',
  '#6d4100',
  '#422700',
];

const alertRed: MantineColorsTuple = [
  '#ffe8f2',
  '#ffc5dc',
  '#ff8bb7',
  '#ff4f92',
  '#ff2678',
  '#f20b63',
  '#c3004d',
  '#95003c',
  '#69002c',
  '#42001b',
];

const investigationViolet: MantineColorsTuple = [
  '#f8ebff',
  '#efccff',
  '#df99ff',
  '#cc5cff',
  '#b82cff',
  '#a300f5',
  '#8100c3',
  '#620094',
  '#47006b',
  '#2b0042',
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
      '#f1f5f7',
      '#d5dde1',
      '#9daab0',
      '#68757b',
      '#424c51',
      '#2b3338',
      '#20272b',
      '#171d20',
      '#101416',
      '#090c0e',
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
          boxShadow: '0 0 0 1px rgba(18, 205, 244, 0.08), 0 0 14px rgba(18, 205, 244, 0.08)',
        },
      },
    },
    ActionIcon: {
      styles: {
        root: {
          boxShadow: '0 0 0 1px rgba(18, 205, 244, 0.06)',
        },
      },
    },
    Badge: {
      styles: {
        root: {
          letterSpacing: 0,
          boxShadow: '0 0 12px color-mix(in srgb, currentColor 22%, transparent)',
        },
      },
    },
    SegmentedControl: {
      styles: {
        root: {
          backgroundColor: 'var(--mantine-color-dark-8)',
          border: '1px solid var(--mantine-color-dark-5)',
          boxShadow: 'inset 0 0 18px rgba(0, 184, 230, 0.08)',
        },
        indicator: {
          boxShadow: '0 0 18px rgba(255, 189, 0, 0.26)',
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
  file: '#35dcff',
  process: '#42e925',
  'registry key': '#ffd21f',
  'registry value': '#ff9f1c',
  'Windows service': '#b82cff',
  'scheduled task': '#ff2678',
  'autorun entry': '#ff5bd6',
  'eventlog entry': '#00b8e6',
  'AmCache entry': '#74f54b',
  'shim cache entry': '#ffbd00',
  'shellbag entry': '#ff6b6b',
  'SRUM Resource Usage Entry': '#df99ff',
  'jump list entry': '#80ebff',
  'web page visit': '#00f0c8',
  'web download': '#9cff38',
};

export function getObjectTypeColor(type: string): string {
  return objectTypeColors[type] || '#8da2b0';
}
