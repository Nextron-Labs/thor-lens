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
  // THOR Lens ships its two fonts (main.tsx loads them), so the interface
  // looks the same on every system. Inter is for the interface. JetBrains
  // Mono is for what is read character by character: paths, hashes,
  // identifiers, commands and raw records; figures and labels are not. The
  // names after them are the system's fonts, which show until a font file
  // has loaded and on the sign-in page, which loads no file.
  fontFamily:
    '"Inter Variable", system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", "Noto Sans", sans-serif',
  fontFamilyMonospace:
    '"JetBrains Mono Variable", ui-monospace, "SF Mono", SFMono-Regular, "Cascadia Mono", Menlo, Consolas, "Liberation Mono", monospace',
  headings: {
    fontWeight: '650',
  },
  defaultRadius: 'sm',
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
        // Controls are flat: a glow around every button and badge competes
        // with the score colours, which are the signal on these pages.
        root: {
          letterSpacing: 0,
          fontWeight: 600,
        },
      },
    },
    // A filled badge in a score colour glows in that colour: the score is the
    // signal of these pages, and the only thing on them that glows.
    Badge: {
      styles: (_theme: unknown, props: { color?: string; variant?: string }) => ({
        root: {
          letterSpacing: '0.02em',
          boxShadow: (props.variant ?? 'filled') === 'filled' && isScoreBandColor(props.color)
            ? '0 0 12px color-mix(in srgb, var(--badge-bg) 55%, transparent)'
            : undefined,
        },
      }),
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
        },
        label: {
          lineHeight: '16px',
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
    // A dialog's close button shows only an ×; this names it for screen
    // readers. A dialog that names its own keeps that name.
    Modal: {
      defaultProps: {
        centered: true,
        overlayProps: {
          backgroundOpacity: 0.78,
          blur: 2,
        },
        closeButtonProps: { 'aria-label': 'Close dialog' },
      },
    },
    Drawer: {
      defaultProps: {
        closeButtonProps: { 'aria-label': 'Close dialog' },
      },
    },
    Tabs: {
      defaultProps: {
        variant: 'default',
      },
      styles: {
        tab: {
          fontWeight: 600,
        },
      },
    },
  },
});

// One colour per object type, from green through blue to violet. None is the
// amber of a Warning or the red of an Alert, or the pink next to red: a type
// never looks like a high score. Black badge text reads on each. Execution evidence (process, AmCache, shim cache)
// is green, the registry blue and persistence violet.
const objectTypeColors: Record<string, string> = {
  file: '#35dcff',
  process: '#11c558',
  'registry key': '#0584dc',
  'registry value': '#3dbadb',
  'registry scheduled task': '#748cc6',
  'windows service': '#b82cff',
  'scheduled task': '#ae60da',
  'autorun entry': '#dcbcf1',
  'eventlog entry': '#7b8cff',
  'log line': '#8da2b0',
  'wmi element': '#b88cff',
  'amcache entry': '#7aee93',
  'powershell module analysis cache module entry': '#54d6a0',
  'shim cache entry': '#a7e0ad',
  'shim cache': '#affebf',
  'shim database entry': '#65ae7c',
  'shellbag entry': '#956dad',
  'srum resource usage entry': '#df99ff',
  'jump list entry': '#80ebff',
  'web page visit': '#00f0c8',
  'web download': '#309745',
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

// The colours of the (at most four) hosts the timeline compares: magenta,
// lavender, mint and pale yellow. The score colours, which the strip sits on,
// are THOR's green, blue, amber and red, so each host colour takes a hue
// between two of those, at least 30 degrees from both. They stay apart from
// the score colours and from each other under protanopia, deuteranopia and
// tritanopia, by lightness where the hues fall together. Hosts outside the
// comparison are grouped as Other in a lighter grey than the unscored band.
const hostnameComparisonColors = [
  '#c54ebe',
  '#bca8fd',
  '#83cfbd',
  '#e9e9ab',
] as const;

// The host swatches outside the timeline: the four comparison colours, then
// a paler or deeper shade of each (pale pink, mauve, pale aqua and khaki), so
// a host's swatch is the colour its name prefers in the timeline or a shade
// of it. The four shades keep the comparison colours' distance from the
// score colours and stay apart from each other under each dichromacy.
const hostnameColors = [
  ...hostnameComparisonColors,
  '#f2c8ef',
  '#ab88c1',
  '#b4fbfa',
  '#b4ab88',
] as const;

export const NEUTRAL_HOST_COLOR = '#949698';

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

// The swatch of a host in Operations, the receiver panels, the seal and
// scan-deletion dialogs and the case summary, hashed from its name so it is
// the same in each of them. The timeline's filters, rows, details and host
// breakdown use the collision-free comparison colours above instead.
export function getHostnameColor(hostname: string): string {
  const normalized = hostname.trim().toLowerCase();
  if (!normalized) return '#8da2b0';
  return hostnameColors[hostnameHash(normalized) % hostnameColors.length];
}
