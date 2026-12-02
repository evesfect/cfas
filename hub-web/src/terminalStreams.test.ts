import { describe, expect, it } from "vitest";
import type { ClientMessage } from "./hubSocket";
import { TerminalStreams } from "./terminalStreams";

const text = (chunks: Uint8Array[]) => chunks.map((c) => new TextDecoder().decode(c)).join("");

// output is the hub's output message for session 1 holding text at offset.
const output = (offset: number, data: string) => ({
  type: "output" as const,
  session: 1,
  offset,
  data: btoa(data),
});

function setup() {
  const sent: ClientMessage[] = [];
  const streams = new TerminalStreams((m) => sent.push(m));
  const window = () => {
    const got: Uint8Array[] = [];
    const close = streams.open(1, (d) => got.push(d));
    return { got, close };
  };
  return { sent, streams, window };
}

describe("TerminalStreams", () => {
  it("subscribes from the start when the first window opens", () => {
    const { sent, window } = setup();
    window();
    expect(sent).toEqual([{ type: "subscribe", session: 1, since: 0 }]);
  });

  it("gives a new window the replay without repeating it to windows that have it", () => {
    const { sent, streams, window } = setup();
    const first = window();
    streams.receive(output(0, "abc"));
    const second = window();
    expect(sent.at(-1)).toEqual({ type: "subscribe", session: 1, since: 0 });
    streams.receive(output(0, "abcdef")); // the hub's replay for the new window
    expect(text(first.got)).toBe("abcdef");
    expect(text(second.got)).toBe("abcdef");
  });

  it("resubscribes after a reconnect from where every window is", () => {
    const { sent, streams, window } = setup();
    window();
    streams.receive(output(0, "abc"));
    streams.reconnected();
    expect(sent.at(-1)).toEqual({ type: "subscribe", session: 1, since: 3 });
  });

  it("starts a window at the oldest kept output when the start is gone", () => {
    const { streams, window } = setup();
    const w = window();
    streams.receive(output(100, "xyz"));
    expect(text(w.got)).toBe("xyz");
  });

  it("unsubscribes when the session's last window closes", () => {
    const { sent, window } = setup();
    const a = window();
    const b = window();
    a.close();
    expect(sent.some((m) => m.type === "unsubscribe")).toBe(false);
    b.close();
    expect(sent.at(-1)).toEqual({ type: "unsubscribe", session: 1 });
  });
});
