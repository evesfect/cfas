import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { IssueList } from "./api";
import type { Session } from "./hubSocket";
import { IssuesPage } from "./IssuesPage";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const issues: IssueList = {
  statuses: ["Backlog", "Ready", "Implementing"],
  issues: [
    { number: 14, title: "Combat", body: "", url: "https://github.com/eve/game/issues/14", labels: [], status: "Implementing" },
    { number: 12, title: "Dash", body: "", url: "https://github.com/eve/game/issues/12", labels: [], status: "Ready" },
  ],
};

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

// hub stubs fetch with answers by path and returns the calls made.
function hub(answers: Record<string, () => Response>) {
  const fetch = vi.fn<(path: string, init?: RequestInit) => Promise<Response>>(async (path) => (answers[path] ?? (() => Response.json(idleSession)))());
  vi.stubGlobal("fetch", fetch);
  return (path: string) => fetch.mock.calls.filter(([p]) => p === path);
}

const listed = () => screen.queryAllByText(/^#\d+/).map((e) => e.textContent);

describe("IssuesPage", () => {
  it("lists the open issues and filters them by Status", async () => {
    hub({ "/issues": () => Response.json(issues) });
    render(<IssuesPage issuesVersion={0} openWindow={() => {}} />);
    await waitFor(() => expect(listed()).toEqual(["#14 Combat", "#12 Dash"]));
    fireEvent.change(screen.getByRole("combobox"), { target: { value: "Ready" } });
    expect(listed()).toEqual(["#12 Dash"]);
  });

  it("assigns an issue to a new agent with one API call", async () => {
    const calls = hub({ "/issues": () => Response.json(issues), "/sessions/idle": () => Response.json([]) });
    const openWindow = vi.fn();
    render(<IssuesPage issuesVersion={0} openWindow={openWindow} />);
    fireEvent.click(await screen.findByRole("button", { name: "Actions for #12" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "New Codex" }));
    await waitFor(() => expect(calls("/issues/12/assign")).toHaveLength(1));
    expect(calls("/issues/12/assign")[0][1]).toMatchObject({ method: "POST", body: JSON.stringify({ agent: "codex" }) });
    expect(openWindow).not.toHaveBeenCalled(); // the new session's window opens when the hub announces it
  });

  it("assigns an issue to an idle session and opens its window", async () => {
    const calls = hub({ "/issues": () => Response.json(issues), "/sessions/idle": () => Response.json([idleSession]) });
    const openWindow = vi.fn();
    render(<IssuesPage issuesVersion={0} openWindow={openWindow} />);
    fireEvent.click(await screen.findByRole("button", { name: "Actions for #12" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /claude:4/ }));
    await waitFor(() => expect(openWindow).toHaveBeenCalledWith(4));
    expect(calls("/issues/12/assign")[0][1]).toMatchObject({ body: JSON.stringify({ session: 4 }) });
  });

  it("shows why GitHub cannot be reached and the latest sync error", async () => {
    hub({ "/issues": () => Response.json({ message: "no GitHub Project is set; set it on the Settings page" }, { status: 502 }) });
    const { unmount } = render(<IssuesPage issuesVersion={0} openWindow={() => {}} />);
    expect(await screen.findByText(/no GitHub Project is set/)).toBeTruthy();
    unmount();
    hub({ "/issues": () => Response.json({ ...issues, syncError: "fake failure" }) });
    render(<IssuesPage issuesVersion={0} openWindow={() => {}} />);
    expect(await screen.findByText("Status sync: fake failure")).toBeTruthy();
  });

  it("fetches the issues again when the hub says they changed", async () => {
    const calls = hub({ "/issues": () => Response.json(issues) });
    const { rerender } = render(<IssuesPage issuesVersion={0} openWindow={() => {}} />);
    await waitFor(() => expect(calls("/issues")).toHaveLength(1));
    rerender(<IssuesPage issuesVersion={1} openWindow={() => {}} />);
    await waitFor(() => expect(calls("/issues")).toHaveLength(2));
  });

  it("creates an issue with one API call", async () => {
    const calls = hub({ "/issues": () => Response.json(issues) });
    render(<IssuesPage issuesVersion={0} openWindow={() => {}} />);
    await waitFor(() => expect(listed()).toHaveLength(2));
    fireEvent.click(screen.getByRole("button", { name: "New" }));
    fireEvent.change(await screen.findByLabelText("Title"), { target: { value: "Jump" } });
    fireEvent.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => expect(calls("/issues").filter(([, init]) => init?.method === "POST")).toHaveLength(1));
    expect(calls("/issues").find(([, init]) => init?.method === "POST")![1]).toMatchObject({ body: JSON.stringify({ title: "Jump", body: "", status: "Backlog" }) });
  });
});
