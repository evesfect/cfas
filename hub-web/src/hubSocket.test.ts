import { afterEach, describe, expect, it, vi } from "vitest";
import { connectHub, type Message } from "./hubSocket";

// FakeSocket stands in for WebSocket and records every connection the client opens.
class FakeSocket {
  static opened: FakeSocket[] = [];
  onmessage: ((e: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  closed = false;
  constructor(public url: string) {
    FakeSocket.opened.push(this);
  }
  close() {
    this.closed = true;
  }
  receive(m: Message) {
    this.onmessage?.({ data: JSON.stringify(m) });
  }
  drop() {
    this.onclose?.();
  }
}

afterEach(() => {
  FakeSocket.opened = [];
  vi.useRealTimers();
});

describe("connectHub", () => {
  it("reconnects after the connection drops and delivers messages again", () => {
    vi.useFakeTimers();
    const got: Message[] = [];
    const disconnects: number[] = [];
    const hub = connectHub("ws://hub/ws", {
      onMessage: (m) => got.push(m),
      onDisconnect: () => disconnects.push(1),
      retryMs: 50,
      WebSocketImpl: FakeSocket as unknown as typeof WebSocket,
    });

    FakeSocket.opened[0].receive({ type: "health", services: [] });
    FakeSocket.opened[0].drop();
    expect(disconnects).toHaveLength(1);
    expect(FakeSocket.opened).toHaveLength(1);
    vi.advanceTimersByTime(50);
    expect(FakeSocket.opened).toHaveLength(2);

    FakeSocket.opened[1].receive({ type: "health", services: [{ name: "workreg", url: "", reachable: true }] });
    expect(got).toHaveLength(2);

    hub.stop();
    FakeSocket.opened[1].drop();
    vi.advanceTimersByTime(50);
    expect(FakeSocket.opened).toHaveLength(2); // no reconnect after stop
    expect(FakeSocket.opened[1].closed).toBe(true);
  });
});
