// The selected page and the Issues page's Project are presentation state, saved in the browser only (HUB-UI-PLAN.md §7).
const pageKey = "hub.page.v1";
const issuesProjectKey = "hub.issuesProject.v1";

type Get = Pick<Storage, "getItem">;
type Set = Pick<Storage, "setItem">;

function load<T>(storage: Get, key: string, valid: (v: unknown) => v is T): T | undefined {
  try {
    const saved: unknown = JSON.parse(storage.getItem(key) ?? "null");
    if (valid(saved)) return saved;
  } catch {
    // Unreadable or unavailable storage reads as nothing saved.
  }
  return undefined;
}

function save(storage: Set, key: string, value: unknown) {
  try {
    storage.setItem(key, JSON.stringify(value));
  } catch {
    // A browser that refuses storage just doesn't keep the choice.
  }
}

/** Returns the page last shown, if any; the caller checks it still exists. */
export const loadPage = (storage: Get) => load(storage, pageKey, (v): v is string => typeof v === "string");
export const savePage = (storage: Set, page: string) => save(storage, pageKey, page);

/** Returns the Project the Issues page last showed, or undefined for none. */
export const loadIssuesProject = (storage: Get) => load(storage, issuesProjectKey, (v): v is number => typeof v === "number");
export const saveIssuesProject = (storage: Set, project: number | undefined) => save(storage, issuesProjectKey, project ?? null);
