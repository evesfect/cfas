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
export type GitHubProject = Schemas["GitHubProject"];
export type GitHubProjectRef = Schemas["GitHubProjectRef"];
export type GitHubProjectUpdate = Schemas["GitHubProjectUpdate"];
export type ProjectField = Schemas["ProjectField"];
export type StatusMap = Schemas["StatusMap"];
export type TaskState = Schemas["TaskState"];

/** A failed hub API call, with the error body the hub or a service sent. */
export class ApiError extends Error {
  constructor(
    message: string,
    readonly body: unknown,
  ) {
    super(message);
  }
}

type ServiceError = { error?: { message?: string } };

/** Makes one hub API call and throws an ApiError on failure. */
export async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    headers: body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!res.ok) {
    // The hub's errors carry message; a service's, passed on unchanged, carry error.message.
    const err = (await res.json().catch(() => null)) as (Partial<Schemas["Error"]> & ServiceError) | null;
    throw new ApiError(err?.message ?? err?.error?.message ?? `${method} ${path}: ${res.status}`, err);
  }
  return (res.status === 204 ? undefined : await res.json()) as T;
}

export const createSession = (s: NewSession) => request<Session>("POST", "/sessions", s);
export const renameSession = (id: number, name: string) => request<Session>("PATCH", `/sessions/${id}`, { name });
export const killSession = (id: number) => request<void>("DELETE", `/sessions/${id}`);
export const listShells = () => request<ShellCommand[]>("GET", "/shells");
export const getSettings = () => request<Settings>("GET", "/settings");
export const updateSettings = (u: SettingsUpdate) => request<Settings>("PATCH", "/settings", u);
export const listIssues = (project?: number) => request<IssueList>("GET", project === undefined ? "/issues" : `/issues?project=${project}`);
export const createIssue = (i: IssueCreate) => request<Issue>("POST", "/issues", i);
export const updateIssue = (n: number, u: IssueUpdate) => request<Issue>("PATCH", `/issues/${n}`, u);
export const assignIssue = (n: number, a: Assignment) => request<Session>("POST", `/issues/${n}/assign`, a);
export const listIdleSessions = () => request<Session[]>("GET", "/sessions/idle");
export const listProjects = () => request<GitHubProject[]>("GET", "/github/projects");
export const listAvailableProjects = () => request<GitHubProjectRef[]>("GET", "/github/projects/available");
export const addProject = (p: Schemas["GitHubProjectAdd"]) => request<GitHubProject>("POST", "/github/projects", p);
export const updateProject = (id: number, u: GitHubProjectUpdate) => request<GitHubProject>("PATCH", `/github/projects/${id}`, u);
export const removeProject = (id: number) => request<void>("DELETE", `/github/projects/${id}`);
export const listProjectFields = (id: number) => request<ProjectField[]>("GET", `/github/projects/${id}/fields`);
