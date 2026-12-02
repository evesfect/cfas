import { describe, expect, it } from "vitest";
import { actionFor } from "./keymap";

const key = (code: string, mods: Partial<Record<"altKey" | "ctrlKey" | "metaKey" | "shiftKey", boolean>> = {}) => ({
  code,
  altKey: false,
  ctrlKey: false,
  metaKey: false,
  shiftKey: false,
  ...mods,
});

describe("actionFor", () => {
  it.each([
    ["Alt+] toggles the sidebar", key("BracketRight", { altKey: true }), "toggleSidebar"],
    ["Alt+A selects every window", key("KeyA", { altKey: true }), "selectAll"],
    ["Ctrl+] stays with the terminal", key("BracketRight", { ctrlKey: true }), undefined],
    ["Ctrl+A stays with the terminal", key("KeyA", { ctrlKey: true }), undefined],
    ["AltGr (Ctrl+Alt) stays with the terminal", key("BracketRight", { altKey: true, ctrlKey: true }), undefined],
    ["] alone stays with the terminal", key("BracketRight"), undefined],
  ])("%s", (_, event, want) => {
    expect(actionFor(event)).toBe(want);
  });
});
