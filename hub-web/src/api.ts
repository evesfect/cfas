import type { components } from "./api.gen";

type Schemas = components["schemas"];
export type NewSession = Schemas["NewSession"];
export type Settings = Schemas["Settings"];
export type SettingsUpdate = Schemas["SettingsUpdate"];
type Session = Schemas["Session"];
export type ShellCommand = Schemas["ShellCommand"];
export type Issue = Schemas["Issue"];
export type IssueList = Schemas["IssueList"];
export type IssueCreate = Schemas["IssueCreate"];
export type IssueUpdate = Schemas["IssueUpdate"];
export type Assignment = Schemas["Assignment"];

// request makes one hub API call and throws the hub's error message on failure.
async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    headers: body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!res.ok) {
    const err = (await res.json().catch(() => null)) as Schemas["Error"] | null;
    throw new Error(err?.message ?? `${method} ${path}: ${res.status}`);
  }
  return (res.status === 204 ? undefined : await res.json()) as T;
}

export const createSession = (s: NewSession) => request<Session>("POST", "/sessions", s);
export const renameSession = (id: number, name: string) => request<Session>("PATCH", `/sessions/${id}`, { name });
export const killSession = (id: number) => request<void>("DELETE", `/sessions/${id}`);
export const listShells = () => request<ShellCommand[]>("GET", "/shells");
export const getSettings = () => request<Settings>("GET", "/settings");
export const updateSettings = (u: SettingsUpdate) => request<Settings>("PATCH", "/settings", u);
export const listIssues = () => request<IssueList>("GET", "/issues");
export const createIssue = (i: IssueCreate) => request<Issue>("POST", "/issues", i);
export const updateIssue = (n: number, u: IssueUpdate) => request<Issue>("PATCH", `/issues/${n}`, u);
export const assignIssue = (n: number, a: Assignment) => request<Session>("POST", `/issues/${n}/assign`, a);
export const listIdleSessions = () => request<Session[]>("GET", "/sessions/idle");
