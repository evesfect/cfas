// Window layout of the workspaces (HUB-UI-PLAN.md §3, §5.1–5.2). Every function is pure:
// it returns a new layout and leaves its argument unchanged.

export interface Win {
  id: string;
  session: number;
  minimized: boolean;
}

/** A column of windows; sizes[i] is row i's share of the column height, in percent. */
export interface Column {
  rows: Win[];
  sizes: number[];
}

/** A workspace's window panel; sizes[i] is column i's share of the width, in percent. */
export interface Workspace {
  id: string;
  name: string;
  columns: Column[];
  sizes: number[];
  /** The window shown alone by Hide others. */
  focus?: string;
}

export interface Layout {
  workspaces: Workspace[];
  /** The active workspace, which gets new windows even while Work is in front. */
  active: string;
  /** The Work tab, when open (HUB-UI-PLAN.md §3). */
  work?: "open" | "front";
}

/** The ID of the Work tab among the top-bar tabs. */
export const workTab = "work";

/** Where a dragged window is dropped on another: its middle swaps, its edges split. */
export type Zone = "center" | "top" | "bottom" | "left" | "right";

export const emptyLayout = (id: string = crypto.randomUUID()): Layout => ({
  workspaces: [{ id, name: "Workspace 1", columns: [], sizes: [] }],
  active: id,
});

export const windowsOf = (ws: Workspace): Win[] => ws.columns.flatMap((c) => c.rows);

function locate(l: Layout, winId: string) {
  for (const ws of l.workspaces) {
    for (let c = 0; c < ws.columns.length; c++) {
      const r = ws.columns[c].rows.findIndex((w) => w.id === winId);
      if (r >= 0) return { ws, c, r, win: ws.columns[c].rows[r] };
    }
  }
  return undefined;
}

function updateWorkspace(l: Layout, id: string, f: (ws: Workspace) => Workspace): Layout {
  return { ...l, workspaces: l.workspaces.map((ws) => (ws.id === id ? f(ws) : ws)) };
}

function updateWindow(l: Layout, winId: string, f: (w: Win) => Win): Layout {
  return {
    ...l,
    workspaces: l.workspaces.map((ws) => ({
      ...ws,
      columns: ws.columns.map((c) => ({ ...c, rows: c.rows.map((w) => (w.id === winId ? f(w) : w)) })),
    })),
  };
}

// splice returns a copy of list with deleteCount items at i replaced by items.
const splice = <T>(list: T[], i: number, deleteCount: number, ...items: T[]) => {
  const copy = [...list];
  copy.splice(i, deleteCount, ...items);
  return copy;
};

// giveSpace removes slot i from sizes, giving its share to the next slot, or the previous one if it was last.
function giveSpace(sizes: number[], i: number): number[] {
  const to = i + 1 < sizes.length ? i + 1 : i - 1;
  return sizes.map((s, j) => (j === to ? s + sizes[i] : s)).filter((_, j) => j !== i);
}

/** Opens a window for session in workspace wsId, in the column with the fewest windows. */
export function openWindow(l: Layout, wsId: string, session: number, id: string): Layout {
  const win: Win = { id, session, minimized: false };
  return updateWorkspace(l, wsId, (ws) => {
    if (ws.columns.length === 0) return { ...ws, columns: [{ rows: [win], sizes: [100] }], sizes: [100] };
    const c = ws.columns.reduce((best, col, i) => (col.rows.length < ws.columns[best].rows.length ? i : best), 0);
    const col = ws.columns[c];
    const last = col.sizes.length - 1;
    const half = col.sizes[last] / 2;
    const column = { rows: [...col.rows, win], sizes: [...col.sizes.slice(0, last), half, half] };
    return { ...ws, columns: splice(ws.columns, c, 1, column) };
  });
}

/** Closes a window; its space goes to its neighbour in the column, or to the neighbouring column. */
export function closeWindow(l: Layout, winId: string): Layout {
  const at = locate(l, winId);
  if (!at) return l;
  return updateWorkspace(l, at.ws.id, (ws) => {
    const col = ws.columns[at.c];
    const focus = ws.focus === winId ? undefined : ws.focus;
    if (col.rows.length === 1) {
      return { ...ws, focus, columns: ws.columns.filter((_, i) => i !== at.c), sizes: giveSpace(ws.sizes, at.c) };
    }
    const column = { rows: col.rows.filter((w) => w.id !== winId), sizes: giveSpace(col.sizes, at.r) };
    return { ...ws, focus, columns: splice(ws.columns, at.c, 1, column) };
  });
}

/** Drops window dragged onto window target (HUB-UI-PLAN.md §5.2). */
export function dropWindow(l: Layout, dragged: string, target: string, zone: Zone): Layout {
  const from = locate(l, dragged);
  const to = locate(l, target);
  if (!from || !to || dragged === target || from.ws.id !== to.ws.id) return l;
  if (zone === "center") {
    // Windows keep no size of their own: each takes the other's slot.
    const swapped = updateWindow(l, dragged, () => ({ ...to.win, id: "\0swap" }));
    return updateWindow(updateWindow(swapped, target, () => from.win), "\0swap", () => to.win);
  }
  const removed = closeWindow(l, dragged);
  const t = locate(removed, target)!;
  return updateWorkspace(removed, t.ws.id, (ws) => {
    const col = ws.columns[t.c];
    if (zone === "top" || zone === "bottom") {
      const half = col.sizes[t.r] / 2;
      const r = zone === "top" ? t.r : t.r + 1;
      const column = { rows: splice(col.rows, r, 0, from.win), sizes: splice(col.sizes, t.r, 1, half, half) };
      return { ...ws, columns: splice(ws.columns, t.c, 1, column) };
    }
    const half = ws.sizes[t.c] / 2;
    const c = zone === "left" ? t.c : t.c + 1;
    return {
      ...ws,
      columns: splice(ws.columns, c, 0, { rows: [from.win], sizes: [100] }),
      sizes: splice(ws.sizes, t.c, 1, half, half),
    };
  });
}

/** Moves a window to another workspace, where it opens like a new window. */
export function moveToWorkspace(l: Layout, winId: string, wsId: string): Layout {
  const at = locate(l, winId);
  if (!at || at.ws.id === wsId) return l;
  return openWindow(closeWindow(l, winId), wsId, at.win.session, at.win.id);
}

export const toggleMinimize = (l: Layout, winId: string): Layout => updateWindow(l, winId, (w) => ({ ...w, minimized: !w.minimized }));

/** Hide others: the window fills the panel until toggled again. */
export function toggleFocus(l: Layout, winId: string): Layout {
  const at = locate(l, winId);
  if (!at) return l;
  return updateWorkspace(l, at.ws.id, (ws) => ({ ...ws, focus: ws.focus === winId ? undefined : winId }));
}

export function setColumnSizes(l: Layout, wsId: string, sizes: number[]): Layout {
  return updateWorkspace(l, wsId, (ws) => ({ ...ws, sizes }));
}

export function setRowSizes(l: Layout, wsId: string, column: number, sizes: number[]): Layout {
  return updateWorkspace(l, wsId, (ws) => ({ ...ws, columns: ws.columns.map((c, i) => (i === column ? { ...c, sizes } : c)) }));
}

/** Adds an empty workspace named after the highest-numbered one, and activates it. */
export function addWorkspace(l: Layout, id: string = crypto.randomUUID()): Layout {
  const highest = Math.max(0, ...l.workspaces.map((ws) => Number(/^Workspace (\d+)$/.exec(ws.name)?.[1] ?? 0)));
  return { ...behindWork(l), workspaces: [...l.workspaces, { id, name: `Workspace ${highest + 1}`, columns: [], sizes: [] }], active: id };
}

export const renameWorkspace = (l: Layout, id: string, name: string): Layout => updateWorkspace(l, id, (ws) => ({ ...ws, name }));

/** Closes a workspace's windows (not their sessions). Closing the last one leaves one empty workspace. */
export function closeWorkspace(l: Layout, id: string): Layout {
  const i = l.workspaces.findIndex((ws) => ws.id === id);
  if (i < 0) return l;
  const workspaces = l.workspaces.filter((ws) => ws.id !== id);
  if (workspaces.length === 0) return { ...emptyLayout(), work: l.work };
  const active = l.active === id ? workspaces[Math.min(i, workspaces.length - 1)].id : l.active;
  return { ...l, workspaces, active };
}

/** The tab in front: the Work tab or the active workspace. */
export const tabOf = (l: Layout) => (l.work === "front" ? workTab : l.active);

const behindWork = (l: Layout): Layout => ({ ...l, work: l.work && "open" });

/** Opens the Work tab in front; it opens at most once. */
export const openWork = (l: Layout): Layout => ({ ...l, work: "front" });

export const closeWork = (l: Layout): Layout => ({ ...l, work: undefined });

/** Brings a top-bar tab, the Work tab or a workspace, to the front. */
export const selectTab = (l: Layout, id: string): Layout => (id === workTab ? openWork(l) : { ...behindWork(l), active: id });

/**
 * Brings a window showing session to the front: an existing one in any workspace, or else a
 * new one, with ID id, in the active workspace. Returns the layout and the window's ID.
 */
export function showSession(l: Layout, session: number, id: string): [Layout, string] {
  for (const ws of l.workspaces) {
    const win = windowsOf(ws).find((w) => w.session === session);
    if (win) return [selectTab(l, ws.id), win.id];
  }
  return [selectTab(openWindow(l, l.active, session, id), l.active), id];
}
