import {
  colorsTuple,
  createTheme,
  defaultVariantColorsResolver,
  type CSSVariablesResolver,
  type MantineColorsTuple,
} from '@mantine/core';
import { isScoreBandColor, scoreBandColorName, THOR_SCORE_BANDS } from './utils/thorScore';

// The accent of the interface: the selection, the focus ring, links and the
// main action of a dialog. It is a cyan, 40 degrees of hue from the blue of
// the Notice score band, so that a selected row never looks like a score.
const signalBlue: MantineColorsTuple = [
  '#e8f8fc',
  '#c6edf6',
  '#94dcec',
  '#62c9e0',
  '#3bb6d2',
  '#2aa0bd',
  '#2494b0',
  '#1f88a3',
  '#1b7790',
  '#166379',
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

// The colours that say nothing about what a control does: the accent, which
// is the default, and grey.
function isNeutralColor(color: string | undefined): boolean {
  return color === undefined || color === 'forensicBlue' || color === 'gray';
}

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
    // The greys of the interface, of one hue, each with one role:
    //   0-3  text: primary, strong secondary, secondary, placeholder
    //   4    the edge of a control, such as a field or a button
    //   5    the line between two regions
    //   6    the window's frame (toolbar, sidebar, status bar) and what
    //        floats above the window (dialogs, menus)
    //   7    the content, where the work is
    //   8    what is set into a surface: fields, code, a table's head
    //   9    the darkest inset, for a value shown to be copied
    // A region is told from its neighbour by a line (5), not by a box of
    // another grey: only 6, 7 and 8 are surfaces.
    dark: [
      '#e4e5e9',
      '#c9cbd1',
      '#a2a5ad',
      '#73767e',
      '#454850',
      '#33353b',
      '#25262b',
      '#1b1c1f',
      '#141517',
      '#101113',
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
  // Headings have the sizes of a window's titles, not of a page's headlines.
  headings: {
    fontWeight: '600',
    sizes: {
      h1: { fontSize: '20px', lineHeight: '1.3' },
      h2: { fontSize: '17px', lineHeight: '1.35' },
      h3: { fontSize: '15px', lineHeight: '1.4' },
      h4: { fontSize: '13px', lineHeight: '1.45' },
      h5: { fontSize: '12px', lineHeight: '1.5' },
      h6: { fontSize: '11px', lineHeight: '1.5' },
    },
  },
  // Controls have the 6px corners of a desktop control; `xs` is for what
  // sits inside one.
  radius: {
    xs: '4px',
    sm: '6px',
    md: '8px',
    lg: '10px',
    xl: '14px',
  },
  defaultRadius: 'sm',
  // A control keeps the arrow, as in a desktop application; only a link
  // shows the hand (index.css).
  cursorType: 'default',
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
    // A button is a neutral control. The one filled button of a view or a
    // dialog is its main action, in the accent, or in red when it destroys
    // something. A `light` button is drawn as a neutral control too, and
    // keeps its colour only in its text, when that colour says something:
    // red for what removes, orange for what warns.
    Button: {
      defaultProps: {
        size: 'xs',
      },
      vars: (_theme: unknown, props: { variant?: string; color?: string }) => ({
        root: props.variant === 'light'
          ? {
            '--button-bg': 'var(--mantine-color-default)',
            '--button-hover': 'var(--mantine-color-default-hover)',
            '--button-bd': '1px solid var(--mantine-color-default-border)',
            ...(isNeutralColor(props.color) ? { '--button-color': 'var(--mantine-color-dark-0)' } : {}),
          }
          : {},
      }),
      styles: {
        root: {
          letterSpacing: 0,
          fontWeight: 500,
        },
      },
    },
    ActionIcon: {
      vars: (_theme: unknown, props: { variant?: string; color?: string }) => ({
        root: props.variant === 'light'
          ? {
            '--ai-bg': 'var(--mantine-color-default)',
            '--ai-hover': 'var(--mantine-color-default-hover)',
            '--ai-bd': '1px solid var(--mantine-color-default-border)',
            ...(isNeutralColor(props.color) ? { '--ai-color': 'var(--mantine-color-dark-1)' } : {}),
          }
          : {},
      }),
    },
    // A filled badge is a label, in the case its text is written in, with
    // the corners of a control. A filled badge in a score colour glows in that
    // colour: the score is the signal of these pages, and the only thing on
    // them that glows.
    Badge: {
      defaultProps: {
        radius: 'xs',
      },
      // A light or outlined badge names a state or a kind: it is drawn as a
      // dot in its colour with the name beside it (index.css), and a grey
      // one as its name alone. A badge that is a control keeps its shape.
      classNames: (_theme: unknown, props: { color?: string; variant?: string; component?: unknown; onClick?: unknown }) => ({
        root: (props.variant === 'light' || props.variant === 'outline') && !props.component && !props.onClick
          ? isNeutralColor(props.color) && props.color !== 'forensicBlue'
            ? 'lens-label lens-label--plain'
            : 'lens-label'
          : undefined,
      }),
      styles: (_theme: unknown, props: { color?: string; variant?: string }) => ({
        root: {
          letterSpacing: 0,
          textTransform: 'none' as const,
          fontWeight: 600,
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
    // A dialog floats above the window on the frame's grey, with an edge
    // and a shadow, and dims the window without blurring it. Its close
    // button shows only an ×; this names it for screen readers. A dialog
    // that names its own keeps that name.
    Modal: {
      defaultProps: {
        centered: true,
        radius: 'lg',
        shadow: '0 24px 60px rgba(0, 0, 0, 0.55), 0 2px 8px rgba(0, 0, 0, 0.35)',
        overlayProps: {
          backgroundOpacity: 0.45,
          blur: 0,
        },
        closeButtonProps: { 'aria-label': 'Close dialog' },
      },
      styles: {
        content: {
          background: 'var(--mantine-color-dark-6)',
          border: '1px solid var(--mantine-color-dark-4)',
        },
        header: {
          background: 'var(--mantine-color-dark-6)',
          minHeight: 44,
          paddingBlock: 10,
        },
        title: {
          fontSize: 13,
          fontWeight: 600,
        },
      },
    },
    Drawer: {
      defaultProps: {
        closeButtonProps: { 'aria-label': 'Close dialog' },
        overlayProps: {
          backgroundOpacity: 0.45,
          blur: 0,
        },
      },
    },
    // Menus, popovers and tooltips float as dialogs do.
    Menu: {
      defaultProps: {
        shadow: '0 12px 32px rgba(0, 0, 0, 0.5)',
      },
      styles: {
        dropdown: {
          borderColor: 'var(--mantine-color-dark-4)',
        },
      },
    },
    Popover: {
      defaultProps: {
        shadow: '0 12px 32px rgba(0, 0, 0, 0.5)',
      },
      styles: {
        dropdown: {
          borderColor: 'var(--mantine-color-dark-4)',
        },
      },
    },
    Tooltip: {
      styles: {
        tooltip: {
          background: 'var(--mantine-color-dark-5)',
          color: 'var(--mantine-color-dark-0)',
          border: '1px solid var(--mantine-color-dark-4)',
          fontSize: 12,
        },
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

// A button, a field and the fill of a selected segment sit on all three
// surfaces, so they have a grey of their own, lighter than each. A field is
// set into its surface.
export const cssVariablesResolver: CSSVariablesResolver = () => ({
  variables: {},
  light: {},
  dark: {
    '--mantine-color-default': '#2e3036',
    '--mantine-color-default-hover': '#383a41',
    '--mantine-color-default-border': 'var(--mantine-color-dark-4)',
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
