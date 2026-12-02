export type Action = "toggleSidebar" | "selectAll";

export interface Binding {
  code: string;
  label: string;
  action: Action;
  description: string;
}

/** Hub shortcuts all use Alt, so every Ctrl key reaches the focused terminal. */
export const keymap: Binding[] = [
  { code: "BracketRight", label: "Alt+]", action: "toggleSidebar", description: "Open or close the sidebar" },
  { code: "KeyA", label: "Alt+A", action: "selectAll", description: "Select every window in the workspace" },
];

/** Mouse shortcuts, listed on the Keybinds page with the keys. */
export const mouseBindings = [
  { label: "Alt+click", description: "Add a window to the selection" },
  { label: "Alt+drag", description: "Add every window the lasso touches to the selection" },
];

type KeyLike = Pick<KeyboardEvent, "code" | "altKey" | "ctrlKey" | "metaKey">;

export function actionFor(e: KeyLike): Action | undefined {
  // Ctrl+Alt is AltGr on many layouts, which types characters into the terminal.
  if (!e.altKey || e.ctrlKey || e.metaKey) return undefined;
  return keymap.find((b) => b.code === e.code)?.action;
}
