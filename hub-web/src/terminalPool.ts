import { FitAddon } from "@xterm/addon-fit";
import { WebglAddon } from "@xterm/addon-webgl";
import { Terminal, type ITerminalOptions } from "@xterm/xterm";
import { schemeOf, xtermTheme, type Appearance } from "./appearance";
import type { Session } from "./hubSocket";
import { ResizeGate } from "./resizeGate";
import type { TerminalStreams } from "./terminalStreams";

export interface PooledTerminal {
  term: Terminal;
  fit: FitAddon;
  /** The terminal's element, moved into whichever grid slot shows the window. */
  host: HTMLDivElement;
  /** Sets the session's terminal size to this terminal's. */
  sendSize: () => void;
}

// The width of the terminal's scrollbar, in CSS pixels; xterm takes it from the overview ruler.
const scrollbarWidth = 8;

/** The xterm options an appearance sets; they apply to open terminals as well as new ones. */
export function terminalOptions(a: Appearance): ITerminalOptions {
  return {
    theme: xtermTheme(schemeOf(a)),
    fontFamily: `"${a.fontFamily.replaceAll('"', "")}", "JetBrains Mono", monospace`,
    fontSize: a.fontSize,
    lineHeight: a.lineHeight,
    cursorStyle: a.cursorStyle,
  };
}

/**
 * Keeps one terminal per window for as long as the window exists, so moving,
 * minimizing or hiding a window keeps its buffer. Only a page reload rebuilds
 * terminals from the hub's replay.
 */
export class TerminalPool {
  private entries = new Map<string, PooledTerminal & { close: () => void }>();
  private gate = new ResizeGate();
  private options: ITerminalOptions = {};

  constructor(private streams: TerminalStreams) {}

  /** Returns the window's terminal, creating it on first use, with its element placed in box. */
  attach(windowId: string, { id: session, terminal }: Pick<Session, "id" | "terminal">, box: HTMLElement): PooledTerminal {
    let e = this.entries.get(windowId);
    if (!e) {
      const term = new Terminal({
        ...this.options,
        cursorBlink: true,
        // Set before open: lets the background image show through a translucent background.
        allowTransparency: true,
        // Alt+click selects windows in the hub.
        altClickMovesCursor: false,
        overviewRuler: { width: scrollbarWidth },
        // ConPTY repaints after a resize, so xterm must not reflow as well (no build number: reflow off).
        windowsPty: terminal === "conpty" ? { backend: "conpty" } : undefined,
      });
      const fit = new FitAddon();
      term.loadAddon(fit);
      const host = document.createElement("div");
      host.className = "terminal-host";
      box.appendChild(host);
      term.open(host);
      loadWebgl(term);
      const send = this.streams.send;
      const sendSize = () => send({ type: "resize", session, cols: term.cols, rows: term.rows });
      term.onData((data) => send({ type: "input", session, data }));
      term.onResize(() => this.gate.resized(windowId).forEach(() => sendSize()));
      const stop = this.streams.open(session, (data) => term.write(data));
      e = { term, fit, host, sendSize, close: () => (stop(), term.dispose()) };
      this.entries.set(windowId, e);
    }
    box.appendChild(e.host);
    return e;
  }

  get(windowId: string): PooledTerminal | undefined {
    return this.entries.get(windowId);
  }

  /** Applies an appearance to every terminal, now and later. */
  setAppearance(a: Appearance) {
    this.options = terminalOptions(a);
    for (const e of this.entries.values()) {
      Object.assign(e.term.options, this.options);
      e.fit.fit();
    }
  }

  /** Holds size changes while a pointer is down; returns a function that stops listening. */
  listen(target: Window) {
    const down = () => this.gate.pointerDown();
    const up = () => this.gate.pointerUp().forEach((id) => this.entries.get(id)?.sendSize());
    const events = [["pointerdown", down], ["pointerup", up], ["pointercancel", up]] as const;
    events.forEach(([name, fn]) => target.addEventListener(name, fn, true));
    return () => events.forEach(([name, fn]) => target.removeEventListener(name, fn, true));
  }

  /** Disposes the terminals of windows that no longer exist. */
  keepOnly(windowIds: Set<string>) {
    for (const [id, e] of this.entries) {
      if (!windowIds.has(id)) {
        e.close();
        this.entries.delete(id);
      }
    }
  }
}

// WebGL draws much faster than the DOM while resizing; without it xterm keeps its DOM renderer.
function loadWebgl(term: Terminal) {
  try {
    const webgl = new WebglAddon();
    webgl.onContextLoss(() => webgl.dispose());
    term.loadAddon(webgl);
  } catch {
    // No WebGL in this browser.
  }
}
