import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Session } from "./hubSocket";
import type { Task } from "./work";
import { WorkTab } from "./WorkTab";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const task = (id: string, state: Task["state"], owner: string, extra: Partial<Task> = {}): Task => ({
  id,
  project: "game",
  issue: Number(id.slice(1)) + 10,
  owner,
  state,
  scope: [{ glob: "Assets/A/**", mode: "write" }],
  stale: false,
  createdAt: "2026-12-03T10:00:00Z",
  updatedAt: "2026-12-03T10:00:00Z",
  ...extra,
});

const tasks = [
  task("T1", "awaiting-approval", "claude:3"),
  task("T2", "blocked", "human:eve", { blocker: { kind: "question", text: "Which API?" } }),
  task("T3", "implementing", "codex:4", { blocker: { kind: "question", text: "Old question?", answer: "yes" } }),
];

const agent: Session = {
  id: 3,
  name: "claude:3",
  kind: "agent",
  agent: "claude",
  participant: "claude:3",
  state: "running",
  terminal: "conpty",
  createdAt: "2026-12-03T10:00:00Z",
};

interface Call {
  method: string;
  url: string;
  body?: unknown;
}

// renderWork renders the tab over a fake hub and returns the calls it makes after loading.
const answers: [RegExp, unknown][] = [
  [/\/history$/, []],
  [/^\/workreg\/audit/, { files: [] }],
  [/^\/workreg\/conflicts/, { conflicts: [] }],
  [/^\/workreg\/owners/, { path: "Assets/A.cs" }],
];
const defaultAnswer = (c: Call): [number, unknown] => [200, answers.find(([re]) => re.test(c.url))?.[1] ?? tasks[0]];

async function renderWork(answer: (c: Call) => [number, unknown] = defaultAnswer) {
  const calls: Call[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      const c: Call = { method: init?.method ?? "GET", url, body: init?.body ? JSON.parse(String(init.body)) : undefined };
      calls.push(c);
      const [status, body] =
        c.method === "GET" && url.startsWith("/workreg/tasks?") ? [200, tasks] : url === "/workreg/holds" ? [200, []] : answer(c);
      return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
    }),
  );
  const showSession = vi.fn();
  render(<WorkTab changes={0} sessions={[agent]} showSession={showSession} />);
  await screen.findByText("T1");
  const loads = calls.length;
  return { actions: () => calls.slice(loads), showSession };
}

const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
const menu = (taskId: string, item: string) => {
  click(`Actions for ${taskId}`);
  fireEvent.click(screen.getByRole("menuitem", { name: item }));
};
const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const check = (label: string) => fireEvent.click(screen.getByLabelText(label));

describe("Work tab", () => {
  it("loads active tasks and holds", async () => {
    const calls: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        calls.push(url);
        return new Response(JSON.stringify(url === "/workreg/holds" ? [] : tasks), { status: 200 });
      }),
    );
    render(<WorkTab changes={0} sessions={[]} showSession={() => {}} />);
    await screen.findByText("T1");
    expect(calls.sort()).toEqual(["/workreg/holds", "/workreg/tasks?active=true"]);
  });

  it.each<[string, () => void, Call]>([
    ["Approve", () => menu("T1", "Approve"), { method: "POST", url: "/workreg/tasks/T1/approve" }],
    [
      "Reject",
      () => {
        menu("T1", "Reject…");
        type("Feedback", "dash is too short");
        click("Reject");
      },
      { method: "POST", url: "/workreg/tasks/T1/reject", body: { feedback: "dash is too short" } },
    ],
    [
      "Answer",
      () => {
        menu("T2", "Answer…");
        type("Answer", "use the old API");
        click("Unblock");
      },
      { method: "DELETE", url: "/workreg/tasks/T2/blocker", body: { answer: "use the old API" } },
    ],
    [
      "Add scope",
      () => {
        menu("T1", "Add scope…");
        type("Paths", "Assets/B/**, Assets/C.cs");
        click("Add");
      },
      {
        method: "PATCH",
        url: "/workreg/tasks/T1/scope",
        body: {
          add: [
            { glob: "Assets/B/**", mode: "write" },
            { glob: "Assets/C.cs", mode: "write" },
          ],
          force: false,
        },
      },
    ],
    ["Remove scope", () => menu("T1", "Remove Assets/A/**"), { method: "PATCH", url: "/workreg/tasks/T1/scope", body: { remove: ["Assets/A/**"] } }],
    [
      "Recover to a participant",
      () => {
        menu("T1", "Recover…");
        type("Participant", "claude:4");
        click("Recover");
      },
      { method: "POST", url: "/workreg/tasks/T1/recover", body: { to: "claude:4" } },
    ],
    [
      "Recover by releasing",
      () => {
        menu("T1", "Recover…");
        check("Release it");
        check("Keep changed files");
        click("Recover");
      },
      { method: "POST", url: "/workreg/tasks/T1/recover", body: { release: true, keepFiles: true } },
    ],
    [
      "Release",
      () => {
        menu("T1", "Release…");
        click("Release");
      },
      { method: "POST", url: "/workreg/tasks/T1/release", body: { keepFiles: false } },
    ],
    [
      "Release keeping files",
      () => {
        menu("T1", "Release…");
        check("Keep changed files");
        click("Release");
      },
      { method: "POST", url: "/workreg/tasks/T1/release", body: { keepFiles: true } },
    ],
    ["History", () => menu("T1", "History"), { method: "GET", url: "/workreg/tasks/T1/history" }],
    ["Audit one task", () => menu("T1", "Audit"), { method: "GET", url: "/workreg/audit?task=T1" }],
    ["Audit all", () => click("Run audit"), { method: "GET", url: "/workreg/audit" }],
    [
      "Owner of a path",
      () => {
        type("Path", "Assets/A.cs");
        click("Find owner");
      },
      { method: "GET", url: "/workreg/owners?path=Assets%2FA.cs" },
    ],
    [
      "Claim",
      () => {
        click("Claim…");
        type("Issue", "4");
        type("Systems", "ui");
        click("Claim");
      },
      { method: "POST", url: "/workreg/tasks", body: { issue: 4, systems: ["ui"], mode: "write", force: false } },
    ],
    [
      "Check conflicts",
      () => {
        click("Claim…");
        type("Issue", "4");
        type("Paths", "Assets/**");
        click("Check conflicts");
      },
      { method: "POST", url: "/workreg/conflicts/check", body: { issue: 4, paths: ["Assets/**"], mode: "write" } },
    ],
    ["Show finished", () => check("Show finished"), { method: "GET", url: "/workreg/tasks" }],
  ])("%s is one hub call", async (_, act, want) => {
    const { actions } = await renderWork();
    act();
    await waitFor(() => expect(actions()).toHaveLength(1));
    expect(actions()[0]).toEqual(want);
  });

  it("shows the holders of a conflicting claim and then lets the owner override", async () => {
    const conflict = { glob: "Assets/**", otherGlob: "Assets/A/**", task: { id: "T1", issue: 11, owner: "claude:3" } };
    const { actions } = await renderWork((c) =>
      c.body && (c.body as { force?: boolean }).force ? [201, tasks[0]] : [409, { error: { code: "conflict", message: "scope conflict" }, conflicts: [conflict] }],
    );
    click("Claim…");
    type("Issue", "4");
    type("Paths", "Assets/**");
    click("Claim");
    await screen.findByText(/Assets\/A\/\*\* of T1/);
    check("Override conflicts");
    click("Claim");
    await waitFor(() => expect(actions()).toHaveLength(2));
    expect(actions()[1].body).toEqual({ issue: 4, paths: ["Assets/**"], mode: "write", force: true });
  });

  it("shows a blocker only while the task is blocked", async () => {
    await renderWork();
    expect(screen.getByText(/Which API\?/)).toBeTruthy();
    expect(screen.queryByText(/Old question\?/)).toBeNull();
  });

  it("links an agent's task to its session's window", async () => {
    const { showSession, actions } = await renderWork();
    click("Show claude:3's window");
    expect(showSession).toHaveBeenCalledWith(3);
    expect(actions()).toHaveLength(0);
    expect(screen.queryByRole("button", { name: "Show human:eve's window" })).toBeNull();
  });
});
