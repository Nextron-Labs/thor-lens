import { colorsTuple, createTheme, defaultVariantColorsResolver, type MantineColorsTuple } from '@mantine/core';
import { isScoreBandColor, scoreBandColorName, THOR_SCORE_BANDS } from './utils/thorScore';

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
    // One colour per score band, such as scoreAlert, from utils/thorScore.ts.
    ...Object.fromEntries(THOR_SCORE_BANDS.map(({ band, color }) => [scoreBandColorName(band), colorsTuple(color)])),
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
  // A filled badge or button in a score colour has black text, as the score
  // badges of the table and the inspector have: white does not read on the
  // light score colours.
  variantColorResolver: (input) => {
    const colors = defaultVariantColorsResolver(input);
    return input.variant === 'filled' && isScoreBandColor(input.color)
      ? { ...colors, color: 'var(--mantine-color-black)' }
      : colors;
  },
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
      defaultProps: {
        size: 'xs',
      },
      styles: {
        root: {
          // 3px padding + 1px border + a 22px label gives the same 30px
          // control height as xs buttons and inputs, so toolbar rows align.
          padding: 3,
          backgroundColor: 'var(--mantine-color-dark-8)',
          border: '1px solid var(--mantine-color-dark-5)',
          boxShadow: 'inset 0 0 18px rgba(0, 184, 230, 0.08)',
        },
        label: {
          lineHeight: '16px',
        },
        indicator: {
          boxShadow: '0 0 18px rgba(255, 189, 0, 0.26)',
        },
      },
    },
    // Every text-entry control shares the xs scale (30px, 12px) so mixed
    // forms and toolbars do not alternate between 30px and 36px fields.
    TextInput: {
      defaultProps: {
        size: 'xs',
      },
    },
    PasswordInput: {
      defaultProps: {
        size: 'xs',
      },
    },
    NumberInput: {
      defaultProps: {
        size: 'xs',
      },
    },
    Textarea: {
      defaultProps: {
        size: 'xs',
      },
    },
    MultiSelect: {
      defaultProps: {
        size: 'xs',
      },
    },
    DateInput: {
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
    Radio: {
      defaultProps: {
        size: 'xs',
      },
    },
    RadioGroup: {
      defaultProps: {
        size: 'xs',
      },
    },
    Switch: {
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

const objectTypeColors: Record<string, string> = {
  file: '#35dcff',
  process: '#42e925',
  'registry key': '#ffd21f',
  'registry value': '#ff9f1c',
  'registry scheduled task': '#ff7a18',
  'windows service': '#b82cff',
  'scheduled task': '#ff2678',
  'autorun entry': '#ff5bd6',
  'eventlog entry': '#7b8cff',
  'log line': '#8da2b0',
  'wmi element': '#b88cff',
  'amcache entry': '#74f54b',
  'powershell module analysis cache module entry': '#54d6a0',
  'shim cache entry': '#ffbd00',
  'shim cache': '#f5ca52',
  'shim database entry': '#e9a83a',
  'shellbag entry': '#ff6b6b',
  'srum resource usage entry': '#df99ff',
  'jump list entry': '#80ebff',
  'web page visit': '#00f0c8',
  'web download': '#9cff38',
};

export function getObjectTypeColor(type: string): string {
  const normalizedType = type.trim().toLowerCase();
  const exactColor = objectTypeColors[normalizedType];
  if (exactColor) return exactColor;

  if (normalizedType.includes('process')) return objectTypeColors.process;
  if (normalizedType.includes('registry value')) return objectTypeColors['registry value'];
  if (normalizedType.includes('registry')) return objectTypeColors['registry key'];
  if (normalizedType.includes('service')) return objectTypeColors['windows service'];
  if (normalizedType.includes('scheduled task')) return objectTypeColors['scheduled task'];
  if (normalizedType.includes('autorun')) return objectTypeColors['autorun entry'];
  if (normalizedType.includes('eventlog')) return objectTypeColors['eventlog entry'];
  if (normalizedType.includes('amcache')) return objectTypeColors['amcache entry'];
  if (normalizedType.includes('shim cache')) return objectTypeColors['shim cache entry'];
  if (normalizedType.includes('shellbag')) return objectTypeColors['shellbag entry'];
  if (normalizedType.includes('jump list')) return objectTypeColors['jump list entry'];
  if (normalizedType.includes('web download')) return objectTypeColors['web download'];
  if (normalizedType.includes('web page') || normalizedType.includes('browser')) {
    return objectTypeColors['web page visit'];
  }
  if (normalizedType.includes('file') || normalizedType.includes('mft')) return objectTypeColors.file;

  return '#8da2b0';
}

const hostnameColors = [
  '#35dcff',
  '#42e925',
  '#ffd21f',
  '#ff4f92',
  '#cc5cff',
  '#00f0c8',
  '#ff9f1c',
  '#7b8cff',
] as const;

// The colours of the (at most four) hosts the timeline compares: teal, aqua,
// blue and lavender. They share no hue family with the grey-yellow-red score
// colours, which the strip sits on, and stay apart from them and from each
// other under protanopia, deuteranopia and tritanopia. Hosts outside the
// comparison are grouped as Other in a lighter grey than the unscored band.
const hostnameComparisonColors = [
  '#66caa6',
  '#7fe6ff',
  '#4f82fb',
  '#c59ef4',
] as const;

export const NEUTRAL_HOST_COLOR = '#909496';

function hostnameHash(normalized: string): number {
  let hash = 2166136261;
  for (let index = 0; index < normalized.length; index += 1) {
    hash ^= normalized.charCodeAt(index);
    hash = Math.imul(hash, 16777619);
  }
  return hash >>> 0;
}

// Each host prefers the colour its name hashes to. In the order the hosts
// were chosen, a host takes its preferred colour, or the next free one when
// an earlier host has it. So no two compared hosts share a colour, a host
// that joins does not recolour the others, and one that leaves recolours
// only a host that gave way to it.
export function getComparisonHostnameColor(
  hostname: string,
  comparedHostnames: readonly string[],
): string {
  const normalized = hostname.trim().toLowerCase();
  const taken = new Set<number>();
  for (const candidate of comparedHostnames.slice(0, hostnameComparisonColors.length)) {
    const candidateName = candidate.trim().toLowerCase();
    let slot = hostnameHash(candidateName) % hostnameComparisonColors.length;
    while (taken.has(slot)) slot = (slot + 1) % hostnameComparisonColors.length;
    if (candidateName === normalized) return hostnameComparisonColors[slot];
    taken.add(slot);
  }
  return NEUTRAL_HOST_COLOR;
}

// Supporting host swatches are derived from the hostname so they remain stable
// in filters, table rows, and details. The timeline deliberately does not use
// this eight-color hash for larger categorical sets; explicit breakdowns use
// the collision-free palette above instead.
export function getHostnameColor(hostname: string): string {
  const normalized = hostname.trim().toLowerCase();
  if (!normalized) return '#8da2b0';
  return hostnameColors[hostnameHash(normalized) % hostnameColors.length];
}
