// Bloem "Cinema": Silo's Midnight Cinema palette and Outfit type for Tailwind (tailwind.config.js spreads these
// over upstream's theme). Velvet's noir (surfaces) and pearl (text) scales take Silo's values, so every existing
// screen re-themes; Silo's semantic names are added for the screens ported from Silo's components. Hex values,
// not CSS variables, so opacity modifiers (bg-surface/70) keep working. Keep in step with cinema.css.

export const cinemaColors = {
  noir: {
    950: '#0f0f12',
    900: '#141417',
    850: '#18181c',
    800: '#1c1c20',
    700: '#28282e',
    600: '#2e2e35',
    500: '#4a4a52',
  },
  pearl: {
    50: '#f4f4f7',
    100: '#e8e8ec',
    200: '#d0d0d6',
    300: '#b8b8c0',
    400: '#a8a8b2',
    500: '#9696a0',
    600: '#6e6e78',
  },
  background: '#141417',
  foreground: '#e8e8ec',
  card: { DEFAULT: '#1c1c20', foreground: '#e8e8ec' },
  popover: { DEFAULT: '#18181c', foreground: '#e8e8ec' },
  primary: { DEFAULT: '#e8e8ec', foreground: '#141417' },
  secondary: { DEFAULT: '#232328', foreground: '#d0d0d6' },
  muted: { DEFAULT: '#1c1c20', foreground: '#9696a0' },
  accent: { DEFAULT: '#232328', foreground: '#e8e8ec' },
  destructive: { DEFAULT: '#ef4444', foreground: '#ffffff' },
  surface: { DEFAULT: '#1c1c20', hover: '#232328', raised: '#28282e' },
  border: '#28282e',
  input: '#1c1c20',
  ring: '#e8e8ec',
  sidebar: { DEFAULT: '#0f0f12', foreground: '#e8e8ec', accent: '#1c1c20', border: '#232328' },
};

const outfit = ['Outfit', '-apple-system', 'BlinkMacSystemFont', 'Segoe UI', 'system-ui', 'sans-serif'];
export const cinemaFonts = { display: outfit, body: outfit, sans: outfit };
