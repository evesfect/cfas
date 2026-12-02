import { useEffect, useRef } from "react";
import type { Session } from "./hubSocket";
import type { TerminalPool } from "./terminalPool";

/**
 * Shows a window's terminal in its grid slot. The terminal takes the slot's size and
 * sets the session's terminal size when it is resized and when its window becomes active.
 */
export function TerminalView({
  windowId,
  session,
  pool,
  active,
  epoch,
}: {
  windowId: string;
  session: Session;
  pool: TerminalPool;
  active: boolean;
  /** Changes on every hub (re)connection, when every window resends its size. */
  epoch: number;
}) {
  const box = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const t = pool.attach(windowId, session, box.current!);
    const observer = new ResizeObserver(() => t.fit.fit());
    observer.observe(box.current!);
    t.fit.fit();
    return () => {
      observer.disconnect();
      t.host.remove();
    };
    // The terminal belongs to the window; a change of name or state must not recreate it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [windowId, session.id, pool]);

  useEffect(() => {
    if (active) pool.get(windowId)?.sendSize();
  }, [active, windowId, pool]);

  useEffect(() => {
    pool.get(windowId)?.sendSize();
  }, [epoch, windowId, pool]);

  return <div className="terminal-view" ref={box} />;
}
