import { describe, expect, it } from "vitest";
import { pageFor } from "./keymap";

const key = (code: string, mods: Partial<Record<"altKey" | "ctrlKey" | "metaKey", boolean>> = {}) => ({
  code,
  altKey: false,
  ctrlKey: false,
  metaKey: false,
  ...mods,
});

describe("pageFor", () => {
  it.each([
    ["Alt+1 opens the first page", key("Digit1", { altKey: true }), 0],
    ["Alt+4 opens the fourth page", key("Digit4", { altKey: true }), 3],
    ["Alt+5 opens nothing with four pages", key("Digit5", { altKey: true }), undefined],
    ["Alt+0 opens nothing", key("Digit0", { altKey: true }), undefined],
    ["Alt+A opens nothing", key("KeyA", { altKey: true }), undefined],
    ["1 alone stays with the focused field", key("Digit1"), undefined],
    ["AltGr (Ctrl+Alt) stays with the focused field", key("Digit1", { altKey: true, ctrlKey: true }), undefined],
  ])("%s", (_, event, want) => {
    expect(pageFor(event, 4)).toBe(want);
  });
});
