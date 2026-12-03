import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { GitHubProject, GitHubProjectRef, IssueList, ProjectField } from "./api";
import type { Session } from "./hubSocket";
import { IssuesPage } from "./IssuesPage";

beforeEach(() => localStorage.clear());
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const game: GitHubProject = { id: 1, owner: "eve", org: false, number: 1, title: "Game", url: "https://github.com/users/eve/projects/1", statusField: 7, statusMap: {} };

const allIssues: IssueList = {
  columns: [],
  issues: [
    { number: 15, title: "Outside", body: "", url: "https://github.com/eve/game/issues/15", labels: [] },
    { number: 14, title: "Combat", body: "", url: "https://github.com/eve/game/issues/14", labels: [] },
    { number: 12, title: "Dash", body: "", url: "https://github.com/eve/game/issues/12", labels: [] },
  ],
};

const gameIssues: IssueList = {
  columns: ["Backlog", "Ready", "In Progress"],
  issues: [
    { ...allIssues.issues[1], column: "In Progress" },
    { ...allIssues.issues[2], column: "Ready" },
  ],
};

const fields: ProjectField[] = [
  {
    id: 7,
    name: "Status",
    options: [
      { id: "o-backlog", name: "Backlog" },
      { id: "o-progress", name: "In Progress" },
    ],
  },
  { id: 8, name: "Priority", options: [{ id: "o-p0", name: "P0" }] },
];

const idleSession: Session = {
  id: 4,
  name: "claude:4",
  kind: "agent",
  agent: "claude",
  participant: "claude:4",
  state: "running",
  terminal: "conpty",
  createdAt: "2026-12-03T10:00:00Z",
  issue: 9,
};

const projectHub = {
  "/github/projects": () => Response.json([game]),
  "/issues": () => Response.json(allIssues),
  "/issues?project=1": () => Response.json(gameIssues),
};

// hub stubs fetch with answers by path and returns the calls made.
function hub(answers: Record<string, () => Response>) {
  const fetch = vi.fn<(path: string, init?: RequestInit) => Promise<Response>>(async (path) =>
    (answers[path] ?? (path === "/github/projects" ? () => Response.json([]) : () => Response.json(idleSession)))(),
  );
  vi.stubGlobal("fetch", fetch);
  return (path: string, method = "GET") => fetch.mock.calls.filter(([p, init]) => p === path && (init?.method ?? "GET") === method);
}

const listed = () => screen.queryAllByText(/^#\d+/).map((e) => e.textContent);
const page = (props: { issuesVersion?: number; showSession?: (s: number) => void } = {}) => (
  <IssuesPage issuesVersion={props.issuesVersion ?? 0} showSession={props.showSession ?? (() => {})} />
);

describe("IssuesPage", () => {
  it("lists every open issue without a Project, with no column filter", async () => {
    hub(projectHub);
    render(page());
    await waitFor(() => expect(listed()).toEqual(["#15 Outside", "#14 Combat", "#12 Dash"]));
    expect(document.getElementById("issue-column")).toBeNull();
  });

  it("shows a chosen Project's issues, filters them by column and remembers the Project", async () => {
    hub(projectHub);
    const { unmount } = render(page());
    await waitFor(() => expect(listed()).toHaveLength(3));
    fireEvent.change(document.getElementById("issue-project")!, { target: { value: "1" } });
    await waitFor(() => expect(listed()).toEqual(["#14 Combat", "#12 Dash"]));
    fireEvent.change(document.getElementById("issue-column")!, { target: { value: "Ready" } });
    expect(listed()).toEqual(["#12 Dash"]);
    unmount();
    render(page());
    await waitFor(() => expect(listed()).toEqual(["#14 Combat", "#12 Dash"]));
  });

  it("adds a Project chosen from GitHub's list with one API call", async () => {
    const available: GitHubProjectRef[] = [
      { owner: "eve", org: false, number: 1, title: "Game", url: game.url },
      { owner: "acme", org: true, number: 4, title: "Studio", url: "https://github.com/orgs/acme/projects/4" },
    ];
    const calls = hub({ ...projectHub, "/github/projects/available": () => Response.json(available) });
    render(page());
    fireEvent.click(await screen.findByRole("button", { name: "Project actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Add project…" }));
    await screen.findByRole("menuitem", { name: /Studio/ });
    expect(screen.queryByRole("menuitem", { name: /^Game/ })).toBeNull(); // already added
    fireEvent.click(screen.getByRole("menuitem", { name: /Studio/ }));
    await waitFor(() => expect(calls("/github/projects", "POST")).toHaveLength(1));
    expect(calls("/github/projects", "POST")[0][1]).toMatchObject({ body: JSON.stringify({ owner: "acme", org: true, number: 4 }) });
  });

  it("maps task states to the chosen field's columns with one API call", async () => {
    localStorage.setItem("hub.issuesProject.v1", "1");
    const calls = hub({ ...projectHub, "/github/projects/1/fields": () => Response.json(fields) });
    render(page());
    fireEvent.click(await screen.findByRole("button", { name: "Project actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Settings…" }));
    fireEvent.change(await screen.findByLabelText("Implementing"), { target: { value: "o-progress" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(calls("/github/projects/1", "PATCH")).toHaveLength(1));
    expect(calls("/github/projects/1", "PATCH")[0][1]).toMatchObject({ body: JSON.stringify({ statusField: 7, statusMap: { implementing: "o-progress" } }) });
  });

  it("removes a Project only after confirming", async () => {
    localStorage.setItem("hub.issuesProject.v1", "1");
    const calls = hub(projectHub);
    render(page());
    fireEvent.click(await screen.findByRole("button", { name: "Project actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Remove" }));
    expect(calls("/github/projects/1", "DELETE")).toHaveLength(0);
    fireEvent.click(await screen.findByRole("button", { name: "Remove" }));
    await waitFor(() => expect(calls("/github/projects/1", "DELETE")).toHaveLength(1));
  });

  it("assigns an issue to a new agent with one API call", async () => {
    const calls = hub({ ...projectHub, "/sessions/idle": () => Response.json([]) });
    const showSession = vi.fn();
    render(page({ showSession }));
    fireEvent.click(await screen.findByRole("button", { name: "Actions for #12" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "New Codex" }));
    await waitFor(() => expect(calls("/issues/12/assign", "POST")).toHaveLength(1));
    expect(calls("/issues/12/assign", "POST")[0][1]).toMatchObject({ body: JSON.stringify({ agent: "codex" }) });
    expect(showSession).not.toHaveBeenCalled(); // the new session's window opens when the hub announces it
  });

  it("assigns an issue to an idle session and shows its window, reusing an open one", async () => {
    const calls = hub({ ...projectHub, "/sessions/idle": () => Response.json([idleSession]) });
    const showSession = vi.fn();
    render(page({ showSession }));
    fireEvent.click(await screen.findByRole("button", { name: "Actions for #12" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /claude:4/ }));
    await waitFor(() => expect(showSession).toHaveBeenCalledWith(4));
    expect(calls("/issues/12/assign", "POST")[0][1]).toMatchObject({ body: JSON.stringify({ session: 4 }) });
  });

  it("shows why GitHub cannot be reached and the latest sync error", async () => {
    hub({ "/issues": () => Response.json({ message: "no GitHub token" }, { status: 502 }) });
    const { unmount } = render(page());
    expect(await screen.findByText(/no GitHub token/)).toBeTruthy();
    unmount();
    hub({ "/issues": () => Response.json({ ...allIssues, syncError: "fake failure" }) });
    render(page());
    expect(await screen.findByText("Sync: fake failure")).toBeTruthy();
  });

  it("fetches the issues again when the hub says they changed", async () => {
    const calls = hub(projectHub);
    const { rerender } = render(page());
    await waitFor(() => expect(calls("/issues")).toHaveLength(1));
    rerender(page({ issuesVersion: 1 }));
    await waitFor(() => expect(calls("/issues")).toHaveLength(2));
  });

  it("creates an issue in the shown Project's column with one API call", async () => {
    localStorage.setItem("hub.issuesProject.v1", "1");
    const calls = hub(projectHub);
    render(page());
    await waitFor(() => expect(listed()).toHaveLength(2));
    fireEvent.click(screen.getByRole("button", { name: "New" }));
    fireEvent.change(await screen.findByLabelText("Title"), { target: { value: "Jump" } });
    fireEvent.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => expect(calls("/issues", "POST")).toHaveLength(1));
    expect(calls("/issues", "POST")[0][1]).toMatchObject({ body: JSON.stringify({ title: "Jump", body: "", project: 1, column: "Backlog" }) });
  });
});
