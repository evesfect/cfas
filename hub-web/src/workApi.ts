import type { components } from "./api.gen";
import { request } from "./api";
import type { AuditReport, Conflict, Hold, Task, TaskEvent } from "./work";

// Each call is one /workreg operation of the hub, which makes one workreg call (contracts/hub.openapi.yaml).

type Schemas = components["schemas"];
export type ClaimRequest = Schemas["ClaimRequest"];
export type ScopeChange = Schemas["ScopeChange"];
export type RecoverRequest = { to: string } | { release: true; keepFiles: boolean };

const task = (id: string) => `/workreg/tasks/${encodeURIComponent(id)}`;

export const listTasks = (all: boolean) => request<Task[]>("GET", all ? "/workreg/tasks" : "/workreg/tasks?active=true");
export const listHolds = () => request<Hold[]>("GET", "/workreg/holds");
export const taskHistory = (id: string) => request<TaskEvent[]>("GET", `${task(id)}/history`);
export const audit = (id?: string) => request<AuditReport>("GET", id ? `/workreg/audit?task=${encodeURIComponent(id)}` : "/workreg/audit");
export const ownerOf = (path: string) =>
  request<{ path: string; owner?: Schemas["TaskRef"] }>("GET", `/workreg/owners?path=${encodeURIComponent(path)}`);
export const checkConflicts = (c: ClaimRequest) => request<{ conflicts: Conflict[] }>("POST", "/workreg/conflicts/check", c);
export const claim = (c: ClaimRequest) => request<Task>("POST", "/workreg/tasks", c);
export const changeScope = (id: string, c: ScopeChange) => request<Task>("PATCH", `${task(id)}/scope`, c);
export const unblock = (id: string, answer: string) => request<Task>("DELETE", `${task(id)}/blocker`, answer ? { answer } : {});
export const approve = (id: string) => request<Task>("POST", `${task(id)}/approve`);
export const reject = (id: string, feedback: string) => request<Task>("POST", `${task(id)}/reject`, { feedback });
export const release = (id: string, keepFiles: boolean) => request<Task>("POST", `${task(id)}/release`, { keepFiles });
export const recover = (id: string, r: RecoverRequest) => request<Task>("POST", `${task(id)}/recover`, r);
