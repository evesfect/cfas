import type { ITheme } from "@xterm/xterm";
import { builtInSchemes, hubScheme } from "./schemes";

/** A Windows Terminal colour scheme, as in its settings.json or iTerm2-Color-Schemes' windowsterminal folder. */
export interface Scheme {
  name: string;
  background: string;
  foreground: string;
  black: string;
  red: string;
  green: string;
  yellow: string;
  blue: string;
  purple: string;
  cyan: string;
  white: string;
  brightBlack: string;
  brightRed: string;
  brightGreen: string;
  brightYellow: string;
  brightBlue: string;
  brightPurple: string;
  brightCyan: string;
  brightWhite: string;
  cursorColor?: string;
  selectionBackground?: string;
}

const colours = [
  "background",
  "foreground",
  "black",
  "red",
  "green",
  "yellow",
  "blue",
  "purple",
  "cyan",
  "white",
  "brightBlack",
  "brightRed",
  "brightGreen",
  "brightYellow",
  "brightBlue",
  "brightPurple",
  "brightCyan",
  "brightWhite",
] as const;
const optionalColours = ["cursorColor", "selectionBackground"] as const;
const isColour = (v: unknown) => typeof v === "string" && /^#[0-9a-f]{6}$/i.test(v);

/** Checks one scheme read from outside, returning it with only the keys the hub uses. */
function toScheme(v: unknown): Scheme {
  const s = (v ?? {}) as Record<string, unknown>;
  if (typeof s.name !== "string" || !s.name.trim()) throw new Error("a scheme needs a name");
  const scheme: Record<string, string> = { name: s.name.trim() };
  for (const key of colours) {
    if (!isColour(s[key])) throw new Error(`${s.name}: ${key} must be a #rrggbb colour`);
    scheme[key] = s[key] as string;
  }
  for (const key of optionalColours) {
    if (s[key] === undefined) continue;
    if (!isColour(s[key])) throw new Error(`${s.name}: ${key} must be a #rrggbb colour`);
    scheme[key] = s[key] as string;
  }
  return scheme as unknown as Scheme;
}

/** Reads Windows Terminal JSON: one scheme, a list of them, or a settings.json with a "schemes" list. */
export function parseSchemes(text: string): Scheme[] {
  let data: unknown;
  try {
    data = JSON.parse(text);
  } catch {
    throw new Error("this is not JSON");
  }
  const withSchemes = data as { schemes?: unknown };
  const list = Array.isArray(data) ? data : Array.isArray(withSchemes?.schemes) ? withSchemes.schemes : [data];
  if (list.length === 0) throw new Error("there is no scheme in it");
  return list.map(toScheme);
}

export type CursorStyle = "block" | "bar" | "underline";

/** How this browser draws terminals; presentation state, kept in the browser (HUB-UI-PLAN.md §8). */
export interface Appearance {
  /** The name of a built-in or imported scheme. */
  scheme: string;
  imported: Scheme[];
  fontFamily: string;
  fontSize: number;
  lineHeight: number;
  cursorStyle: CursorStyle;
  /** The terminal background's opacity, from 0 to 1, so a background image can show through. */
  opacity: number;
}

export const defaultAppearance: Appearance = {
  scheme: hubScheme.name,
  imported: [],
  fontFamily: "JetBrains Mono",
  fontSize: 12,
  lineHeight: 1.2,
  cursorStyle: "block",
  opacity: 1,
};

export const fontSizes = { min: 8, max: 32 };
export const lineHeights = { min: 1, max: 2 };
export const cursorStyles: CursorStyle[] = ["block", "bar", "underline"];

const key = "hub.appearance.v1";
const inRange = (v: unknown, r: { min: number; max: number }) => typeof v === "number" && v >= r.min && v <= r.max;

/** Returns the saved appearance; each value that cannot be read falls back to its default. */
export function loadAppearance(storage: Pick<Storage, "getItem">): Appearance {
  let saved: Partial<Record<keyof Appearance, unknown>>;
  try {
    saved = JSON.parse(storage.getItem(key) ?? "{}") ?? {};
  } catch {
    return defaultAppearance;
  }
  const d = defaultAppearance;
  const imported = Array.isArray(saved.imported)
    ? saved.imported.flatMap((s) => {
        try {
          return [toScheme(s)];
        } catch {
          return [];
        }
      })
    : d.imported;
  return {
    scheme: typeof saved.scheme === "string" ? saved.scheme : d.scheme,
    imported,
    fontFamily: typeof saved.fontFamily === "string" && saved.fontFamily.trim() ? saved.fontFamily : d.fontFamily,
    fontSize: inRange(saved.fontSize, fontSizes) ? (saved.fontSize as number) : d.fontSize,
    lineHeight: inRange(saved.lineHeight, lineHeights) ? (saved.lineHeight as number) : d.lineHeight,
    cursorStyle: cursorStyles.includes(saved.cursorStyle as CursorStyle) ? (saved.cursorStyle as CursorStyle) : d.cursorStyle,
    opacity: inRange(saved.opacity, { min: 0, max: 1 }) ? (saved.opacity as number) : d.opacity,
  };
}

export function saveAppearance(storage: Pick<Storage, "setItem">, a: Appearance) {
  try {
    storage.setItem(key, JSON.stringify(a));
  } catch {
    // A browser that refuses storage just doesn't keep the appearance.
  }
}

export const allSchemes = (a: Appearance) => [...builtInSchemes, ...a.imported];

/** The appearance's scheme, or the hub's own if it no longer exists. */
export const schemeOf = (a: Appearance) => allSchemes(a).find((s) => s.name === a.scheme) ?? hubScheme;

const withAlpha = (colour: string, alpha: number) =>
  colour +
  Math.round(alpha * 255)
    .toString(16)
    .padStart(2, "0");

/** The colour behind a terminal: the scheme's background at the appearance's opacity. */
export const terminalBackground = (a: Appearance) => withAlpha(schemeOf(a).background, a.opacity);

/**
 * The xterm.js colours for a scheme. The terminal's own background is clear, so the colour
 * behind it (terminalBackground) is drawn once, at the chosen opacity.
 */
export function xtermTheme(s: Scheme): ITheme {
  return {
    background: "#00000000",
    foreground: s.foreground,
    cursor: s.cursorColor ?? s.foreground,
    cursorAccent: s.background,
    selectionBackground: s.selectionBackground,
    black: s.black,
    red: s.red,
    green: s.green,
    yellow: s.yellow,
    blue: s.blue,
    magenta: s.purple,
    cyan: s.cyan,
    white: s.white,
    brightBlack: s.brightBlack,
    brightRed: s.brightRed,
    brightGreen: s.brightGreen,
    brightYellow: s.brightYellow,
    brightBlue: s.brightBlue,
    brightMagenta: s.brightPurple,
    brightCyan: s.brightCyan,
    brightWhite: s.brightWhite,
    // xterm draws the scrollbar over its overview ruler; the ruler's border would show as a line.
    overviewRulerBorder: "#00000000",
    scrollbarSliderBackground: withAlpha(s.foreground, 0.2),
    scrollbarSliderHoverBackground: withAlpha(s.foreground, 0.35),
    scrollbarSliderActiveBackground: withAlpha(s.foreground, 0.5),
  };
}

// The background image can be larger than localStorage allows, so it is kept in IndexedDB.
const openFiles = () =>
  new Promise<IDBDatabase>((resolve, reject) => {
    const r = indexedDB.open("hub", 1);
    r.onupgradeneeded = () => r.result.createObjectStore("files");
    r.onsuccess = () => resolve(r.result);
    r.onerror = () => reject(r.error);
  });

const fileRequest = async (mode: IDBTransactionMode, run: (files: IDBObjectStore) => IDBRequest) => {
  const db = await openFiles();
  return new Promise<unknown>((resolve, reject) => {
    const r = run(db.transaction("files", mode).objectStore("files"));
    r.onsuccess = () => resolve(r.result);
    r.onerror = () => reject(r.error);
  }).finally(() => db.close());
};

/** The background image this browser shows behind the windows, if any. */
export async function loadBackground(): Promise<Blob | undefined> {
  try {
    return (await fileRequest("readonly", (f) => f.get("background"))) as Blob | undefined;
  } catch {
    return undefined;
  }
}

export const saveBackground = (image: Blob | undefined) =>
  fileRequest("readwrite", (f) => (image ? f.put(image, "background") : f.delete("background")));
