import { describe, expect, it } from "vitest";
import { touched } from "./selection";

const windows = [
  { id: "a", rect: { left: 0, top: 0, right: 100, bottom: 100 } },
  { id: "b", rect: { left: 100, top: 0, right: 200, bottom: 100 } },
  { id: "c", rect: { left: 0, top: 100, right: 200, bottom: 200 } },
];

describe("lasso", () => {
  it.each<[string, { left: number; top: number; right: number; bottom: number }, string[]]>([
    ["selects a window it touches without covering it", { left: 90, top: 10, right: 95, bottom: 20 }, ["a"]],
    ["selects every window it touches", { left: 90, top: 90, right: 110, bottom: 110 }, ["a", "b", "c"]],
    ["selects nothing outside every window", { left: 300, top: 300, right: 310, bottom: 310 }, []],
  ])("%s", (_, lasso, want) => {
    expect(touched(lasso, windows)).toEqual(want);
  });
});
