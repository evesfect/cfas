import { afterEach, describe, expect, it, vi } from "vitest";
import { connectHub, type Message } from "./hubSocket";

// FakeSocket stands in for WebSocket and records every connection the client opens.
class FakeSocket {
  static readonly OPEN = 1;
  static opened: FakeSocket[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((e: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  readyState = 0;
  closed = false;
  sent: string[] = [];
  constructor(public url: string) {
    FakeSocket.opened.push(this);
  }
  send(data: string) {
    this.sent.push(data);
  }
  close() {
    this.closed = true;
  }
  open() {
    this.readyState = FakeSocket.OPEN;
    this.onopen?.();
  }
  receive(m: Message) {
    this.onmessage?.({ data: JSON.stringify(m) });
  }
  drop() {
    this.readyState = 3;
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
    const opens: number[] = [];
    const disconnects: number[] = [];
    const hub = connectHub("ws://hub/ws", {
      onMessage: (m) => got.push(m),
      onOpen: () => opens.push(1),
      onDisconnect: () => disconnects.push(1),
      retryMs: 50,
      WebSocketImpl: FakeSocket as unknown as typeof WebSocket,
    });

    FakeSocket.opened[0].open();
    FakeSocket.opened[0].receive({ type: "health", services: [] });
    FakeSocket.opened[0].drop();
    expect(disconnects).toHaveLength(1);
    expect(FakeSocket.opened).toHaveLength(1);
    vi.advanceTimersByTime(50);
    expect(FakeSocket.opened).toHaveLength(2);

    FakeSocket.opened[1].open();
    expect(opens).toHaveLength(2); // the client resubscribes on every open
    FakeSocket.opened[1].receive({ type: "health", services: [{ name: "workreg", url: "", reachable: true }] });
    expect(got).toHaveLength(2);

    hub.stop();
    FakeSocket.opened[1].drop();
    vi.advanceTimersByTime(50);
    expect(FakeSocket.opened).toHaveLength(2); // no reconnect after stop
    expect(FakeSocket.opened[1].closed).toBe(true);
  });

  it("sends only while connected", () => {
    const hub = connectHub("ws://hub/ws", { onMessage: () => {}, WebSocketImpl: FakeSocket as unknown as typeof WebSocket });
    const socket = FakeSocket.opened[0];
    hub.send({ type: "unsubscribe", session: 1 });
    expect(socket.sent).toEqual([]);
    socket.open();
    hub.send({ type: "unsubscribe", session: 1 });
    expect(socket.sent.map((s) => JSON.parse(s))).toEqual([{ type: "unsubscribe", session: 1 }]);
    hub.stop();
  });
});
