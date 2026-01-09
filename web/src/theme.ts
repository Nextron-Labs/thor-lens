import { createTheme, MantineColorsTuple } from '@mantine/core';

// ═══════════════════════════════════════════════════════════════════════════
// 🕹️ ARCADE NEON COLOR PALETTE 🕹️
// Inspired by classic arcade games: Pac-Man, Galaga, Tron, Space Invaders
// ═══════════════════════════════════════════════════════════════════════════

// Electric Cyan - Tron legacy blue, laser effects
const arcadeCyan: MantineColorsTuple = [
  '#e0ffff',
  '#b3ffff',
  '#80ffff',
  '#4dffff',
  '#00ffff', // Pure cyan - the hero color
  '#00e5e5',
  '#00cccc',
  '#00b3b3',
  '#009999',
  '#007a7a',
];

// Neon Magenta - Hot pink arcade glow
const arcadeMagenta: MantineColorsTuple = [
  '#ffe6f7',
  '#ffb3e6',
  '#ff80d5',
  '#ff4dc4',
  '#ff00aa', // Vivid magenta
  '#e6009a',
  '#cc0088',
  '#b30077',
  '#990066',
  '#800055',
];

// Pac-Man Yellow - Classic arcade gold
const arcadeYellow: MantineColorsTuple = [
  '#fffde6',
  '#fff9b3',
  '#fff580',
  '#fff14d',
  '#ffeb00', // Pac-Man yellow
  '#e6d400',
  '#ccbc00',
  '#b3a500',
  '#998d00',
  '#807600',
];

// Laser Red - Space Invaders explosions
const arcadeRed: MantineColorsTuple = [
  '#ffe6e6',
  '#ffb3b3',
  '#ff8080',
  '#ff4d4d',
  '#ff1a1a', // Vivid arcade red
  '#e60000',
  '#cc0000',
  '#b30000',
  '#990000',
  '#800000',
];

// Galaga Purple - Alien ships, bonus rounds
const arcadePurple: MantineColorsTuple = [
  '#f3e6ff',
  '#e0b3ff',
  '#cc80ff',
  '#b84dff',
  '#a31aff', // Electric purple
  '#9200e6',
  '#8200cc',
  '#7100b3',
  '#610099',
  '#510080',
];

// Power-Up Green - 1-UP, extra life, bonus
const arcadeGreen: MantineColorsTuple = [
  '#e6ffe6',
  '#b3ffb3',
  '#80ff80',
  '#4dff4d',
  '#00ff00', // Pure lime green
  '#00e600',
  '#00cc00',
  '#00b300',
  '#009900',
  '#008000',
];

// Orange Blaze - Explosions, fire power
const arcadeOrange: MantineColorsTuple = [
  '#fff3e6',
  '#ffddb3',
  '#ffc880',
  '#ffb24d',
  '#ff9d1a', // Vivid orange
  '#e68a00',
  '#cc7a00',
  '#b36b00',
  '#995c00',
  '#804d00',
];

export const theme = createTheme({
  primaryColor: 'arcadeCyan',
  colors: {
    arcadeCyan,
    arcadeMagenta,
    arcadeYellow,
    arcadeRed,
    arcadePurple,
    arcadeGreen,
    arcadeOrange,
    // Legacy aliases for backwards compatibility
    forensicBlue: arcadeCyan,
    forensicGreen: arcadeGreen,
    forensicYellow: arcadeYellow,
    forensicRed: arcadeRed,
    forensicPurple: arcadePurple,
    // Dark theme with deeper blacks for that CRT monitor feel
    dark: [
      '#e0e0e0', // text-primary - bright for contrast
      '#c0c0c0', // text-secondary
      '#a0a0a0', // text-muted
      '#606060', // borders light
      '#404040', // borders
      '#2a2a2a', // border-color
      '#1a1a1a', // bg-tertiary
      '#0f0f0f', // bg-secondary - deep CRT black
      '#080808', // bg-primary - arcade cabinet dark
      '#000000', // deepest - pure black
    ],
  },
  // Retro-futuristic font stack
  fontFamily: '"Press Start 2P", "VT323", "Share Tech Mono", monospace, system-ui',
  fontFamilyMonospace: '"Fira Code", "JetBrains Mono", "VT323", Consolas, monospace',
  defaultRadius: 'xs',
  cursorType: 'pointer',
  components: {
    Button: {
      defaultProps: {
        size: 'xs',
      },
      styles: {
        root: {
          textTransform: 'uppercase' as const,
          letterSpacing: '0.5px',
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
          backgroundOpacity: 0.85,
          blur: 3,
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

// ═══════════════════════════════════════════════════════════════════════════
// Object type colors for the histogram - ARCADE EDITION
// Each color pops like a power-up or enemy sprite!
// ═══════════════════════════════════════════════════════════════════════════
export const objectTypeColors: Record<string, string> = {
  'file': '#00ffff',           // Electric cyan - Tron light cycle
  'process': '#00ff00',        // Lime green - 1-UP mushroom
  'registry key': '#ffeb00',   // Pac-Man yellow
  'registry value': '#ff9d1a', // Orange blaze - fire flower
  'Windows service': '#a31aff', // Electric purple - Galaga boss
  'scheduled task': '#ff1a1a', // Laser red - Space Invader
  'autorun entry': '#ff00aa',  // Hot magenta - bonus stage
  'eventlog entry': '#4dffff', // Light cyan - plasma bolt
  'AmCache entry': '#4dff4d',  // Bright green - power pellet
  'shim cache entry': '#ffb24d', // Warm orange - explosion
  'shellbag entry': '#ff4d4d', // Bright red - game over
  'SRUM Resource Usage Entry': '#cc80ff', // Soft purple - alien UFO
  'jump list entry': '#80ffff', // Aqua cyan - warp zone
  'web page visit': '#00e5e5', // Deep cyan - hyperlink
  'web download': '#00e600',   // Bright green - download complete
};

export function getObjectTypeColor(type: string): string {
  return objectTypeColors[type] || '#606060';
}

