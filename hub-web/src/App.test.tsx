import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import type { ClientMessage, Connect, Handlers, Message, Session } from "./hubSocket";
import { keymap, mouseBindings } from "./keymap";

// xterm needs a real browser; these tests cover the layout around the terminals.
vi.mock("./TerminalView", () => ({ TerminalView: () => null }));

beforeEach(() => localStorage.clear());
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

// renderApp renders the app with a fake hub connection and returns a way to push messages.
function renderApp() {
  let handlers: Handlers | undefined;
  const sent: ClientMessage[] = [];
  const connect: Connect = (_url, h) => {
    handlers = h;
    return { send: (m) => sent.push(m), stop: () => {} };
  };
  render(<App connect={connect} />);
  const push = (m: Message) => act(() => handlers?.onMessage(m));
  push.disconnect = () => act(() => handlers?.onDisconnect?.());
  push.sent = sent;
  return push;
}

const health: Message = {
  type: "health",
  services: [
    { name: "workreg", url: "http://127.0.0.1:7410", reachable: true },
    { name: "validator", url: "http://127.0.0.1:7420", reachable: false, error: "connection refused" },
  ],
};

const session = (id: number, name: string): Session => ({
  id,
  name,
  kind: "agent",
  agent: "claude",
  participant: `claude:${id}`,
  state: "running",
  terminal: "conpty",
  createdAt: "2026-12-02T10:00:00Z",
});

const altKey = (code: string) => fireEvent.keyDown(window, { code, altKey: true });

describe("App", () => {
  it("shows each service's health", () => {
    const push = renderApp();
    push(health);
    expect(screen.getByLabelText("workreg: reachable")).toBeTruthy();
    expect(screen.getByLabelText("validator: unreachable")).toBeTruthy();
  });

  it("shows every service unreachable while the hub is disconnected", () => {
    const push = renderApp();
    push(health);
    push.disconnect();
    expect(screen.getByLabelText("workreg: unreachable")).toBeTruthy();
    expect(screen.getByLabelText("validator: unreachable")).toBeTruthy();
  });

  it("has exactly one view mode active, Mixed by default", () => {
    renderApp();
    const pressed = () =>
      ["Mixed", "Terminal", "Task", "Stats"].filter((name) => screen.getByLabelText(name).getAttribute("aria-pressed") === "true");
    expect(pressed()).toEqual(["Mixed"]);
    fireEvent.click(screen.getByLabelText("Terminal"));
    expect(pressed()).toEqual(["Terminal"]);
  });

  it("opens and closes the sidebar with Alt+], whose Keybinds page lists every shortcut", () => {
    renderApp();
    expect(screen.queryByRole("complementary")).toBeNull();
    altKey("BracketRight");
    fireEvent.click(screen.getByRole("tab", { name: "Keybinds" }));
    const sidebar = screen.getByRole("complementary");
    for (const k of [...keymap, ...mouseBindings]) {
      expect(sidebar.textContent).toContain(k.label.replaceAll("+", ""));
      expect(sidebar.textContent).toContain(k.description);
    }
    altKey("BracketRight");
    expect(screen.queryByRole("complementary")).toBeNull();
  });

  it("leaves Ctrl keys to the focused element", () => {
    renderApp();
    const notPrevented = fireEvent.keyDown(window, { code: "BracketRight", ctrlKey: true });
    expect(notPrevented).toBe(true);
    expect(screen.queryByRole("complementary")).toBeNull();
  });

  it("opens a window for a session started while connected, not for ones already running", () => {
    const push = renderApp();
    push({ type: "sessions", sessions: [session(1, "old")] });
    push({ type: "sessions", sessions: [session(1, "old"), session(2, "fresh")] });
    expect(screen.queryByRole("region", { name: "old" })).toBeNull();
    expect(screen.getByRole("region", { name: "fresh" })).toBeTruthy();
  });

  it("selects every window in the workspace with Alt+A", () => {
    const push = renderApp();
    push({ type: "sessions", sessions: [] });
    push({ type: "sessions", sessions: [session(1, "one"), session(2, "two")] });
    altKey("KeyA");
    for (const name of ["one", "two"]) {
      expect(screen.getByRole("region", { name }).getAttribute("data-selected")).toBe("true");
    }
  });

  describe("Work tab", () => {
    const task = {
      id: "T1",
      project: "game",
      issue: 12,
      owner: "claude:1",
      state: "implementing",
      scope: [],
      stale: false,
      createdAt: "2026-12-03T10:00:00Z",
      updatedAt: "2026-12-03T10:00:00Z",
    };
    const stubWorkreg = () => {
      const fetch = vi.fn<(path: string) => Promise<Response>>(async (path) => Response.json(path.startsWith("/workreg/tasks") ? [task] : []));
      vi.stubGlobal("fetch", fetch);
      return fetch;
    };
    const openWork = async () => {
      fireEvent.click(screen.getByRole("button", { name: "New tab" }));
      fireEvent.click(await screen.findByRole("menuitem", { name: "Work" }));
    };

    it("opens at most once from the new-tab menu", async () => {
      stubWorkreg();
      renderApp();
      await openWork();
      await screen.findByText("T1");
      fireEvent.click(screen.getByRole("tab", { name: /Workspace 1/ }));
      expect(screen.queryByText("T1")).toBeNull();
      await openWork();
      expect(screen.getAllByRole("tab").filter((t) => t.textContent === "Work")).toHaveLength(1);
      await screen.findByText("T1");
    });

    it("reloads tasks on each workreg event", async () => {
      const fetch = stubWorkreg();
      const push = renderApp();
      await openWork();
      await screen.findByText("T1");
      const loads = () => fetch.mock.calls.filter(([path]) => path.startsWith("/workreg/tasks")).length;
      const before = loads();
      push({ type: "event", service: "workreg", event: { seq: 1, type: "task.claimed" } });
      await waitFor(() => expect(loads()).toBe(before + 1));
      push({ type: "event", service: "validator", event: { seq: 1, type: "round.opened" } });
      expect(loads()).toBe(before + 1);
    });

    it("shows the window of a task's session", async () => {
      stubWorkreg();
      const push = renderApp();
      push({ type: "sessions", sessions: [session(1, "agent one")] });
      await openWork();
      fireEvent.click(await screen.findByRole("button", { name: "Show claude:1's window" }));
      expect(screen.queryByText("T1")).toBeNull();
      expect(screen.getByRole("region", { name: "agent one" }).classList.contains("active")).toBe(true);
    });
  });

  it("starts a session with one API call per New menu item", async () => {
    const fetch = vi.fn<(path: string, init?: RequestInit) => Promise<Response>>(async (path) =>
      path === "/shells"
        ? Response.json([{ name: "Git Bash", command: ["bash.exe", "--login", "-i"] }])
        : Response.json(session(3, "claude:3"), { status: 201 }),
    );
    vi.stubGlobal("fetch", fetch);
    renderApp();
    altKey("BracketRight");
    const posts = () => fetch.mock.calls.filter(([path]) => path === "/sessions");
    fireEvent.click(screen.getByRole("button", { name: "New" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Claude" }));
    await waitFor(() => expect(posts()).toHaveLength(1));
    expect(posts()[0][1]).toMatchObject({ method: "POST", body: JSON.stringify({ kind: "agent", agent: "claude" }) });
    fireEvent.click(screen.getByRole("button", { name: "New" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Git Bash" }));
    await waitFor(() => expect(posts()).toHaveLength(2));
    expect(posts()[1][1]).toMatchObject({ body: JSON.stringify({ kind: "shell", shell: ["bash.exe", "--login", "-i"] }) });
  });
});
