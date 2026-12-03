import type { components } from "./api.gen";
import type { Session } from "./hubSocket";

type Schemas = components["schemas"];
export type Task = Schemas["Task"];
export type Hold = Schemas["Hold"];
export type AuditReport = Schemas["AuditReport"];
export type Conflict = Schemas["Conflict"];
export type TaskEvent = Schemas["Event"];
export type ScopeMode = Schemas["ScopeMode"];

/** A human action on a task, each one hub API call. */
export type Action = "approve" | "reject" | "answer" | "scope" | "recover" | "release" | "audit" | "history";

const finished = (t: Task) => t.state === "done" || t.state === "released";

const waiting: Partial<Record<Task["state"], string>> = {
  "awaiting-test": "a test round",
  failed: "a fix",
  "awaiting-approval": "approval",
};

/** What a task waits for, read from its state and blocker; empty when nothing. */
export function waitingFor(t: Task): string {
  if (t.state === "blocked") return t.blocker?.kind === "question" ? "an answer" : "unblocking";
  return waiting[t.state] ?? "";
}

/** The human actions a task's state allows, in menu order. */
export function actionsFor(t: Task): Action[] {
  if (finished(t)) return ["history"];
  return [
    ...(t.state === "awaiting-approval" ? (["approve", "reject"] as const) : []),
    ...(t.state === "blocked" ? (["answer"] as const) : []),
    "scope",
    "recover",
    "release",
    "audit",
    "history",
  ];
}

/** The agent session a task's owner runs in, if this hub started it. */
export const agentSession = (sessions: Session[], owner: string) => sessions.find((s) => s.kind === "agent" && s.participant === owner);
