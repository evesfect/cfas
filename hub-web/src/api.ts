import type { components } from "./api.gen";

type Schemas = components["schemas"];
export type NewSession = Schemas["NewSession"];
export type Settings = Schemas["Settings"];
export type SettingsUpdate = Schemas["SettingsUpdate"];
type Session = Schemas["Session"];
export type ShellCommand = Schemas["ShellCommand"];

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
