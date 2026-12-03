import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import type { Connect, Handlers, Message } from "./hubSocket";

beforeEach(() => {
  localStorage.clear();
  // Every page loads something; an empty answer keeps them quiet.
  vi.stubGlobal("fetch", vi.fn(async () => Response.json([])));
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

// renderApp renders the app with a fake hub connection and returns a way to push messages.
function renderApp() {
  let handlers: Handlers | undefined;
  const connect: Connect = (_url, h) => {
    handlers = h;
    return { stop: () => {} };
  };
  render(<App connect={connect} />);
  const push = (m: Message) => act(() => handlers?.onMessage(m));
  push.disconnect = () => act(() => handlers?.onDisconnect?.());
  return push;
}

const health: Message = {
  type: "health",
  services: [
    { name: "workreg", url: "http://127.0.0.1:7410", reachable: true },
    { name: "validator", url: "http://127.0.0.1:7420", reachable: false, error: "connection refused" },
  ],
};

const pageTitle = () => screen.getByRole("heading", { level: 1 }).textContent;
const pressed = () => ["Work", "Issues", "Settings", "Keybinds"].filter((name) => screen.getByLabelText(name).getAttribute("aria-pressed") === "true");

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

  it("opens the Work page first, and one page at a time from the strip", () => {
    renderApp();
    expect(pressed()).toEqual(["Work"]);
    expect(pageTitle()).toBe("Work");
    fireEvent.click(screen.getByLabelText("Issues"));
    expect(pressed()).toEqual(["Issues"]);
    expect(pageTitle()).toBe("Issues");
  });

  it("opens the Nth page with Alt+N, and leaves AltGr to the focused field", () => {
    renderApp();
    fireEvent.keyDown(window, { code: "Digit3", altKey: true });
    expect(pageTitle()).toBe("Settings");
    const notPrevented = fireEvent.keyDown(window, { code: "Digit2", altKey: true, ctrlKey: true });
    expect(notPrevented).toBe(true);
    expect(pageTitle()).toBe("Settings");
  });

  it("lists every page's shortcut on the Keybinds page", () => {
    renderApp();
    fireEvent.click(screen.getByLabelText("Keybinds"));
    for (const [i, name] of ["Work", "Issues", "Settings", "Keybinds"].entries()) {
      expect(screen.getByText(`Open ${name}`).previousSibling?.textContent).toBe(`Alt${i + 1}`);
    }
  });

  it("remembers the selected page in this browser", () => {
    renderApp();
    fireEvent.click(screen.getByLabelText("Settings"));
    cleanup();
    renderApp();
    expect(pageTitle()).toBe("Settings");
  });

  it("reloads the Work page's tasks on each workreg event", async () => {
    const fetch = vi.fn<(path: string) => Promise<Response>>(async () => Response.json([]));
    vi.stubGlobal("fetch", fetch);
    const push = renderApp();
    const loads = () => fetch.mock.calls.filter(([path]) => path.startsWith("/workreg/tasks")).length;
    await waitFor(() => expect(loads()).toBe(1));
    push({ type: "event", service: "workreg", event: { seq: 1, type: "task.claimed" } });
    await waitFor(() => expect(loads()).toBe(2));
    push({ type: "event", service: "validator", event: { seq: 1, type: "round.opened" } });
    expect(loads()).toBe(2);
  });
});
