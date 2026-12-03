import { emptyLayout, type Layout } from "./layout";

// Workspaces, layouts and the Issues page's Project are presentation state, saved in the browser only (HUB-UI-PLAN.md §8).
const key = "hub.layout.v1";
const issuesProjectKey = "hub.issuesProject.v1";

const isNumberArray = (v: unknown, length: number) => Array.isArray(v) && v.length === length && v.every((n) => typeof n === "number");

function isLayout(v: unknown): v is Layout {
  const l = v as Layout;
  return (
    typeof l === "object" &&
    l !== null &&
    Array.isArray(l.workspaces) &&
    l.workspaces.length > 0 &&
    l.workspaces.some((ws) => ws.id === l.active) &&
    [undefined, "open", "front"].includes(l.work) &&
    l.workspaces.every(
      (ws) =>
        typeof ws.id === "string" &&
        typeof ws.name === "string" &&
        Array.isArray(ws.columns) &&
        isNumberArray(ws.sizes, ws.columns.length) &&
        ws.columns.every(
          (c) =>
            Array.isArray(c.rows) &&
            c.rows.length > 0 &&
            isNumberArray(c.sizes, c.rows.length) &&
            c.rows.every((w) => typeof w.id === "string" && typeof w.session === "number" && typeof w.minimized === "boolean"),
        ),
    )
  );
}

/** Returns the saved layout, or one empty workspace if none can be read. */
export function loadLayout(storage: Pick<Storage, "getItem">): Layout {
  try {
    const saved: unknown = JSON.parse(storage.getItem(key) ?? "null");
    if (isLayout(saved)) return saved;
  } catch {
    // Unreadable or unavailable storage falls through to a fresh layout.
  }
  return emptyLayout();
}

export function saveLayout(storage: Pick<Storage, "setItem">, layout: Layout) {
  try {
    storage.setItem(key, JSON.stringify(layout));
  } catch {
    // A browser that refuses storage just doesn't keep the layout.
  }
}

/** Returns the Project the Issues page last showed, or undefined for none. */
export function loadIssuesProject(storage: Pick<Storage, "getItem">): number | undefined {
  try {
    const saved: unknown = JSON.parse(storage.getItem(issuesProjectKey) ?? "null");
    if (typeof saved === "number") return saved;
  } catch {
    // Unreadable or unavailable storage shows no Project.
  }
  return undefined;
}

export function saveIssuesProject(storage: Pick<Storage, "setItem">, project: number | undefined) {
  try {
    storage.setItem(issuesProjectKey, JSON.stringify(project ?? null));
  } catch {
    // A browser that refuses storage just doesn't keep the choice.
  }
}
