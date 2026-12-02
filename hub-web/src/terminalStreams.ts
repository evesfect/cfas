import type { ClientMessage, OutputMessage } from "./hubSocket";

interface Reader {
  write: (data: Uint8Array) => void;
  /** Offset of the next byte this window has not shown. */
  next: number;
}

/**
 * Routes session output to the windows showing it. The hub keeps one subscription
 * per session per client and replays from the offset asked for; each window skips
 * bytes it has already shown, so a new window gets the replay and the others don't.
 */
export class TerminalStreams {
  private readers = new Map<number, Set<Reader>>();

  constructor(private sendToHub: (m: ClientMessage) => void = () => {}) {}

  /** Sends through this connection from now on; without one, messages are dropped. */
  connectTo(send: (m: ClientMessage) => void) {
    this.sendToHub = send;
  }

  /** Sends a message to the hub. */
  send = (m: ClientMessage) => this.sendToHub(m);

  /** Shows a session's output in a window, from the oldest output the hub kept. Returns close. */
  open(session: number, write: (data: Uint8Array) => void): () => void {
    const reader: Reader = { write, next: 0 };
    let set = this.readers.get(session);
    if (!set) this.readers.set(session, (set = new Set()));
    set.add(reader);
    this.send({ type: "subscribe", session, since: 0 });
    return () => {
      set.delete(reader);
      if (set.size === 0 && this.readers.get(session) === set) {
        this.readers.delete(session);
        this.send({ type: "unsubscribe", session });
      }
    };
  }

  receive(m: OutputMessage) {
    const bytes = Uint8Array.from(atob(m.data), (c) => c.charCodeAt(0));
    const end = m.offset + bytes.length;
    for (const r of this.readers.get(m.session) ?? []) {
      if (r.next >= end) continue;
      r.write(bytes.subarray(Math.max(0, r.next - m.offset)));
      r.next = end;
    }
  }

  /** Resubscribes every open session from the earliest byte any of its windows lacks. */
  reconnected() {
    for (const [session, set] of this.readers) {
      this.send({ type: "subscribe", session, since: Math.min(...[...set].map((r) => r.next)) });
    }
  }
}
