import { describe, expect, it } from "vitest";
import { ResizeGate } from "./resizeGate";

describe("ResizeGate", () => {
  it.each<[string, (g: ResizeGate) => string[][], string[][]]>([
    ["a resize with no pointer down is sent at once", (g) => [g.resized("a")], [["a"]]],
    [
      "resizes during a drag are held and sent once when it ends",
      (g) => [(g.pointerDown(), []), g.resized("a"), g.resized("a"), g.resized("b"), g.pointerUp()],
      [[], [], [], [], ["a", "b"]],
    ],
    ["a press that resizes nothing sends nothing", (g) => [(g.pointerDown(), []), g.pointerUp()], [[], []]],
    ["after a drag, resizes are sent at once again", (g) => [(g.pointerDown(), []), g.pointerUp(), g.resized("a")], [[], [], ["a"]]],
  ])("%s", (_, steps, want) => {
    expect(steps(new ResizeGate())).toEqual(want);
  });
});
