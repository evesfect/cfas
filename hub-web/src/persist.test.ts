import { describe, expect, it } from "vitest";
import { emptyLayout, openWindow, type Layout } from "./layout";
import { loadLayout, saveLayout } from "./persist";

const saved: Layout = openWindow(emptyLayout("w1"), "w1", 7, "x");

const storage = (value: string | null) => ({
  getItem: () => value,
  setItem: () => {},
});

describe("saved layout", () => {
  it("comes back as it was saved", () => {
    let stored: string | null = null;
    saveLayout({ setItem: (_k: string, v: string) => (stored = v) }, saved);
    expect(loadLayout(storage(stored))).toEqual(saved);
  });

  it("keeps the Work tab, and loads layouts saved before it existed", () => {
    expect(loadLayout(storage(JSON.stringify({ ...saved, work: "front" })))).toEqual({ ...saved, work: "front" });
    expect(loadLayout(storage(JSON.stringify(saved)))).toEqual(saved);
  });

  it.each<[string, () => Pick<Storage, "getItem">]>([
    ["an unknown Work tab state", () => storage(JSON.stringify({ ...saved, work: "maybe" }))],
    ["nothing saved", () => storage(null)],
    ["not JSON", () => storage("{")],
    ["not a layout", () => storage(JSON.stringify({ workspaces: "x" }))],
    ["no workspaces", () => storage(JSON.stringify({ workspaces: [], active: "w1" }))],
    ["the active workspace missing", () => storage(JSON.stringify({ ...saved, active: "gone" }))],
    ["sizes not matching windows", () => storage(JSON.stringify({ ...saved, workspaces: [{ ...saved.workspaces[0], sizes: [] }] }))],
    [
      "storage unavailable",
      () => ({
        getItem: () => {
          throw new Error("denied");
        },
      }),
    ],
  ])("falls back to one empty workspace when %s", (_, s) => {
    const l = loadLayout(s());
    expect(l.workspaces).toHaveLength(1);
    expect(l.workspaces[0].columns).toEqual([]);
  });
});
