import type { Scheme } from "./appearance";

/** The hub's own scheme, matching its greys. */
export const hubScheme: Scheme = {
  name: "Hub",
  background: "#1a1a1a",
  foreground: "#d4d4d4",
  black: "#2b2b2b",
  red: "#f14c4c",
  green: "#49b47e",
  yellow: "#e5c07b",
  blue: "#5c8df6",
  purple: "#c678dd",
  cyan: "#56b6c2",
  white: "#d4d4d4",
  brightBlack: "#6b6b6b",
  brightRed: "#ff6b6b",
  brightGreen: "#6fd39c",
  brightYellow: "#f2d08f",
  brightBlue: "#82aaff",
  brightPurple: "#d79cf0",
  brightCyan: "#7fd4de",
  brightWhite: "#ffffff",
  cursorColor: "#ff6c37",
  selectionBackground: "#3e3e3e",
};

// From iTerm2-Color-Schemes' windowsterminal folder (MIT, Mark Badolato and contributors).
export const builtInSchemes: Scheme[] = [
  hubScheme,
  {"name": "Catppuccin Mocha", "black": "#45475a", "red": "#f38ba8", "green": "#a6e3a1", "yellow": "#f9e2af", "blue": "#89b4fa", "purple": "#f5c2e7", "cyan": "#94e2d5", "white": "#bac2de", "brightBlack": "#585b70", "brightRed": "#f7aec2", "brightGreen": "#c2ecbf", "brightYellow": "#fcd682", "brightBlue": "#aeccfc", "brightPurple": "#f398da", "brightCyan": "#b1eae1", "brightWhite": "#a6adc8", "background": "#1e1e2e", "foreground": "#cdd6f4", "cursorColor": "#f5e0dc", "selectionBackground": "#f5e0dc"},
  {"name": "TokyoNight", "black": "#15161e", "red": "#f7768e", "green": "#9ece6a", "yellow": "#e0af68", "blue": "#7aa2f7", "purple": "#bb9af7", "cyan": "#7dcfff", "white": "#a9b1d6", "brightBlack": "#414868", "brightRed": "#f7768e", "brightGreen": "#9ece6a", "brightYellow": "#e0af68", "brightBlue": "#7aa2f7", "brightPurple": "#bb9af7", "brightCyan": "#7dcfff", "brightWhite": "#c0caf5", "background": "#1a1b26", "foreground": "#c0caf5", "cursorColor": "#c0caf5", "selectionBackground": "#33467c"},
  {"name": "Gruvbox Dark", "black": "#282828", "red": "#cc241d", "green": "#98971a", "yellow": "#d79921", "blue": "#458588", "purple": "#b16286", "cyan": "#689d6a", "white": "#a89984", "brightBlack": "#928374", "brightRed": "#fb4934", "brightGreen": "#b8bb26", "brightYellow": "#fabd2f", "brightBlue": "#83a598", "brightPurple": "#d3869b", "brightCyan": "#8ec07c", "brightWhite": "#ebdbb2", "background": "#282828", "foreground": "#ebdbb2", "cursorColor": "#ebdbb2", "selectionBackground": "#665c54"},
  {"name": "Nord", "black": "#3b4252", "red": "#bf616a", "green": "#a3be8c", "yellow": "#ebcb8b", "blue": "#81a1c1", "purple": "#b48ead", "cyan": "#88c0d0", "white": "#e5e9f0", "brightBlack": "#596377", "brightRed": "#bf616a", "brightGreen": "#a3be8c", "brightYellow": "#ebcb8b", "brightBlue": "#81a1c1", "brightPurple": "#b48ead", "brightCyan": "#8fbcbb", "brightWhite": "#eceff4", "background": "#2e3440", "foreground": "#d8dee9", "cursorColor": "#eceff4", "selectionBackground": "#eceff4"},
  {"name": "Dracula", "black": "#21222c", "red": "#ff5555", "green": "#50fa7b", "yellow": "#f1fa8c", "blue": "#bd93f9", "purple": "#ff79c6", "cyan": "#8be9fd", "white": "#f8f8f2", "brightBlack": "#6272a4", "brightRed": "#ff6e6e", "brightGreen": "#69ff94", "brightYellow": "#ffffa5", "brightBlue": "#d6acff", "brightPurple": "#ff92df", "brightCyan": "#a4ffff", "brightWhite": "#ffffff", "background": "#282a36", "foreground": "#f8f8f2", "cursorColor": "#f8f8f2", "selectionBackground": "#44475a"},
];
