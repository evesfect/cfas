import { describe, expect, it } from "vitest";
import { actionsFor, waitingFor, type Task } from "./work";

const task = (state: Task["state"], blocker?: Task["blocker"]): Task => ({
  id: "T1",
  project: "game",
  issue: 12,
  owner: "claude:3",
  state,
  scope: [],
  stale: false,
  createdAt: "2026-12-03T10:00:00Z",
  updatedAt: "2026-12-03T10:00:00Z",
  blocker,
});

const active = ["scope", "recover", "release", "audit", "history"];

describe("a task in the Work tab", () => {
  it.each<[string, Task, string, string[]]>([
    // [rule, task, what it waits for, actions offered]
    ["implementing waits for nothing", task("implementing"), "", active],
    ["a question waits for an answer", task("blocked", { kind: "question", text: "Which API?" }), "an answer", ["answer", ...active]],
    ["a blocker waits for unblocking", task("blocked", { kind: "reason", text: "needs #3" }), "unblocking", ["answer", ...active]],
    ["awaiting test waits for a round", task("awaiting-test"), "a test round", active],
    ["testing is its turn", task("testing"), "", active],
    ["failed waits for a fix", task("failed"), "a fix", active],
    ["awaiting approval can be approved or rejected", task("awaiting-approval"), "approval", ["approve", "reject", ...active]],
    ["done only has history", task("done"), "", ["history"]],
    ["released only has history", task("released"), "", ["history"]],
  ])("%s", (_, t, waiting, actions) => {
    expect(waitingFor(t)).toBe(waiting);
    expect(actionsFor(t)).toEqual(actions);
  });
});
