import { describe, expect, it } from "vitest";
import {
  addWorkspace,
  closeWindow,
  closeWorkspace,
  dropWindow,
  emptyLayout,
  moveToWorkspace,
  openWindow,
  closeWork,
  openWork,
  renameWorkspace,
  selectTab,
  showSession,
  tabOf,
  toggleFocus,
  toggleMinimize,
  type Layout,
  type Workspace,
} from "./layout";

// build makes a one-workspace layout from "a b | c": columns split by "|", window IDs within.
// Every slot starts equal, so size changes are easy to read.
function build(spec: string): Layout {
  const columns = spec
    .split("|")
    .map((c) => c.trim().split(/\s+/).filter(Boolean))
    .filter((c) => c.length > 0);
  const ws: Workspace = {
    id: "w1",
    name: "Workspace 1",
    columns: columns.map((rows) => ({
      rows: rows.map((id) => ({ id, session: id.charCodeAt(0), minimized: false })),
      sizes: rows.map(() => 100 / rows.length),
    })),
    sizes: columns.map(() => 100 / columns.length),
  };
  return { workspaces: [ws], active: "w1" };
}

// shape prints the active workspace back in build's notation.
function shape(l: Layout): string {
  const ws = l.workspaces.find((w) => w.id === l.active)!;
  return ws.columns.map((c) => c.rows.map((r) => r.id).join(" ")).join(" | ");
}

const ws = (l: Layout) => l.workspaces.find((w) => w.id === l.active)!;

describe("layout rules", () => {
  it.each<[string, string, (l: Layout) => Layout, string]>([
    ["a new window goes to the column with the fewest windows", "a b | c", (l) => openWindow(l, l.active, 1, "n"), "a b | c n"],
    ["on a tie, the leftmost such column", "a | b", (l) => openWindow(l, l.active, 1, "n"), "a n | b"],
    ["the first window gets a column", "", (l) => openWindow(l, l.active, 1, "n"), "n"],
    ["drop on a window swaps the two", "a b | c", (l) => dropWindow(l, "a", "c", "center"), "c b | a"],
    ["drop on a top edge splits that window, dropped one on top", "a | b c", (l) => dropWindow(l, "a", "c", "top"), "b a c"],
    ["drop on a bottom edge splits that window, dropped one below", "a b | c", (l) => dropWindow(l, "a", "c", "bottom"), "b | c a"],
    ["drop on a left edge makes a new column there", "a b | c", (l) => dropWindow(l, "b", "c", "left"), "a | b | c"],
    ["drop on a right edge makes a new column there", "a b | c", (l) => dropWindow(l, "a", "b", "right"), "b | a | c"],
    ["drop on itself changes nothing", "a b", (l) => dropWindow(l, "a", "a", "top"), "a b"],
    ["closing leaves the others", "a b | c", (l) => closeWindow(l, "b"), "a | c"],
    ["closing a column's last window removes the column", "a | b", (l) => closeWindow(l, "b"), "a"],
  ])("%s", (_, start, act, want) => {
    expect(shape(act(build(start)))).toBe(want);
  });

  it.each<[string, string, (l: Layout) => Layout, number[][], number[]]>([
    // [rule, start, action, row sizes per column, column sizes]
    ["swapped windows take each other's slot size", "a b | c", (l) => dropWindow(l, "a", "c", "center"), [[50, 50], [100]], [50, 50]],
    ["a split window shares its slot with the dropped one", "a | b c", (l) => dropWindow(l, "a", "c", "top"), [[50, 25, 25]], [100]],
    ["a new column takes half of the column it splits", "a b | c", (l) => dropWindow(l, "b", "c", "left"), [[100], [100], [100]], [50, 25, 25]],
    ["a closed window's space goes to its neighbour below", "a b c", (l) => closeWindow(l, "a"), [[200 / 3, 100 / 3]], [100]],
    ["the last window's space goes to the one above", "a b c", (l) => closeWindow(l, "c"), [[100 / 3, 200 / 3]], [100]],
    ["a closed column's space goes to its right neighbour", "a | b | c", (l) => closeWindow(l, "a"), [[100], [100]], [200 / 3, 100 / 3]],
    ["the last column's space goes to its left neighbour", "a | b | c", (l) => closeWindow(l, "c"), [[100], [100]], [100 / 3, 200 / 3]],
    ["a new window splits the last slot of its column", "a b | c", (l) => openWindow(l, l.active, 1, "n"), [[50, 50], [50, 50]], [50, 50]],
  ])("%s", (_, start, act, rows, columns) => {
    const got = ws(act(build(start)));
    expect(got.columns.map((c) => c.sizes.map((s) => +s.toFixed(3)))).toEqual(rows.map((r) => r.map((s) => +s.toFixed(3))));
    expect(got.sizes.map((s) => +s.toFixed(3))).toEqual(columns.map((s) => +s.toFixed(3)));
  });

  it("hide others shows one window until toggled again, and ends when it closes", () => {
    let l = toggleFocus(build("a b"), "a");
    expect(ws(l).focus).toBe("a");
    expect(ws(toggleFocus(l, "a")).focus).toBeUndefined();
    l = closeWindow(l, "a");
    expect(ws(l).focus).toBeUndefined();
  });

  it("minimize toggles", () => {
    const l = toggleMinimize(build("a b"), "a");
    expect(ws(l).columns[0].rows[0].minimized).toBe(true);
    expect(ws(toggleMinimize(l, "a")).columns[0].rows[0].minimized).toBe(false);
  });

  it("a window moved to another workspace leaves this one and joins that one's layout", () => {
    let l = addWorkspace(build("a b | c"), "w2");
    expect(l.active).toBe("w2");
    l = moveToWorkspace({ ...l, active: "w1" }, "c", "w2");
    expect(shape(l)).toBe("a b");
    expect(shape({ ...l, active: "w2" })).toBe("c");
  });

  it.each<[string, (l: Layout) => Layout, string[], string]>([
    // [rule, action, workspace names, active workspace]
    ["a new workspace is numbered after the highest", (l) => addWorkspace(l, "w2"), ["Workspace 1", "Workspace 2"], "w2"],
    ["rename changes only the name", (l) => renameWorkspace(l, "w1", "UI"), ["UI"], "w1"],
    ["closing a workspace activates its neighbour", (l) => closeWorkspace(addWorkspace(l, "w2"), "w2"), ["Workspace 1"], "w1"],
    ["closing the last workspace leaves one empty", (l) => closeWorkspace(l, "w1"), ["Workspace 1"], "new"],
  ])("%s", (_, act, names, active) => {
    const l = act(build("a"));
    expect(l.workspaces.map((w) => w.name)).toEqual(names);
    if (active !== "new") expect(l.active).toBe(active);
    if (active === "new") expect(shape(l)).toBe("");
  });

  it("starts with one empty workspace", () => {
    expect(emptyLayout("w1")).toEqual({ workspaces: [{ id: "w1", name: "Workspace 1", columns: [], sizes: [] }], active: "w1" });
  });
});

describe("Work tab", () => {
  it.each<[string, (l: Layout) => Layout, string, Layout["work"]]>([
    // [rule, action, tab in front, Work tab]
    ["opening Work puts it in front", (l) => openWork(l), "work", "front"],
    ["opening Work again only puts it in front", (l) => openWork(selectTab(openWork(l), "w1")), "work", "front"],
    ["choosing a workspace puts Work behind, still open", (l) => selectTab(openWork(l), "w1"), "w1", "open"],
    ["choosing Work's tab puts it in front", (l) => selectTab(selectTab(openWork(l), "w1"), "work"), "work", "front"],
    ["closing Work shows the active workspace", (l) => closeWork(openWork(l)), "w1", undefined],
    ["a new workspace goes in front of Work", (l) => addWorkspace(openWork(l), "w2"), "w2", "open"],
    ["closing a workspace keeps Work", (l) => closeWorkspace(openWork(addWorkspace(l, "w2")), "w2"), "work", "front"],
    ["closing the last workspace keeps Work", (l) => closeWorkspace(openWork(l), "w1"), "work", "front"],
  ])("%s", (_, act, tab, work) => {
    const l = act(build("a"));
    expect(tabOf(l)).toBe(tab);
    expect(l.work).toBe(work);
  });

  it("showing a session with a window brings that window's workspace to the front", () => {
    const start = openWork({ ...addWorkspace(build("a"), "w2") });
    const [l, win] = showSession(start, "a".charCodeAt(0), "n");
    expect(win).toBe("a");
    expect(tabOf(l)).toBe("w1");
    expect(shape(l)).toBe("a");
  });

  it("showing a session without a window opens one in the active workspace, in front", () => {
    const [l, win] = showSession(openWork(build("a")), 9, "n");
    expect(win).toBe("n");
    expect(tabOf(l)).toBe("w1");
    expect(shape(l)).toBe("a n");
  });
});
