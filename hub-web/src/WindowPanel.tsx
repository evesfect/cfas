import { Button } from "@blueprintjs/core";
import { Drag, Expand, Eye, EyeClosed, Minus, StatsReport, TaskList, Terminal, Xmark } from "iconoir-react/regular";
import { Fragment, useRef, useState, type Dispatch, type DragEvent, type MouseEvent, type SetStateAction } from "react";
import { Group, Panel, Separator } from "react-resizable-panels";
import type { Session } from "./hubSocket";
import {
  closeWindow,
  dropWindow,
  openWindow,
  setColumnSizes,
  setRowSizes,
  toggleFocus,
  toggleMinimize,
  type Layout,
  type Win,
  type Workspace,
  type Zone,
} from "./layout";
import { touched, type Rect } from "./selection";
import type { TerminalPool } from "./terminalPool";
import { TerminalView } from "./TerminalView";

/** Drag data types: a window being moved, or a session dragged from the sidebar. */
export const windowMime = "application/x-hub-window";
export const sessionMime = "application/x-hub-session";

// Windows have a minimum size; a minimized window keeps only its topbar (HUB-UI-PLAN.md §5.2, §5.6).
const minColumnWidth = "160px";
const minRowHeight = "80px";
const minimizedHeight = "24px";
// The share of a window's width or height, from an edge, that splits instead of swapping.
const edgeShare = 0.25;
// Only the terminal scrolls; the window around it never does.
const noScroll = { overflow: "hidden" } as const;

function zoneAt(e: DragEvent, el: HTMLElement): Zone {
  const r = el.getBoundingClientRect();
  const x = (e.clientX - r.left) / r.width;
  const y = (e.clientY - r.top) / r.height;
  const edges: [Zone, number][] = [
    ["top", y],
    ["bottom", 1 - y],
    ["left", x],
    ["right", 1 - x],
  ];
  const [zone, distance] = edges.reduce((a, b) => (b[1] < a[1] ? b : a));
  return distance < edgeShare ? zone : "center";
}

const capitalize = (s: string) => s[0].toUpperCase() + s.slice(1);

export interface PanelProps {
  ws: Workspace;
  setLayout: Dispatch<SetStateAction<Layout>>;
  sessions: Map<number, Session>;
  selection: Set<string>;
  setSelection: Dispatch<SetStateAction<Set<string>>>;
  activeWindow?: string;
  setActiveWindow: (id: string) => void;
  pool: TerminalPool;
  epoch: number;
}

export function WindowPanel(props: PanelProps) {
  const { ws, setLayout, setSelection } = props;
  const panel = useRef<HTMLDivElement>(null);
  // The lasso in viewport coordinates, and the panel's corner to draw it relative to.
  const [lasso, setLasso] = useState<{ rect: Rect; left: number; top: number }>();

  // Alt+drag draws a lasso; Alt+click is a lasso of no size, which touches the window under it.
  const startLasso = (e: MouseEvent) => {
    if (!e.altKey || e.button !== 0) return;
    e.preventDefault();
    e.stopPropagation();
    const start = { x: e.clientX, y: e.clientY };
    const rect = (x: number, y: number): Rect => ({
      left: Math.min(start.x, x),
      top: Math.min(start.y, y),
      right: Math.max(start.x, x),
      bottom: Math.max(start.y, y),
    });
    const { left, top } = panel.current!.getBoundingClientRect();
    setLasso({ rect: rect(start.x, start.y), left, top });
    const move = (m: globalThis.MouseEvent) => setLasso({ rect: rect(m.clientX, m.clientY), left, top });
    const up = (m: globalThis.MouseEvent) => {
      window.removeEventListener("mousemove", move);
      window.removeEventListener("mouseup", up);
      setLasso(undefined);
      const windows = [...panel.current!.querySelectorAll<HTMLElement>("[data-window-id]")].map((el) => ({
        id: el.dataset.windowId!,
        rect: el.getBoundingClientRect(),
      }));
      const hit = touched(rect(m.clientX, m.clientY), windows);
      setSelection((s) => new Set([...s, ...hit]));
    };
    window.addEventListener("mousemove", move);
    window.addEventListener("mouseup", up);
  };

  const onDragOver = (e: DragEvent) => {
    if (e.dataTransfer.types.includes(sessionMime)) e.preventDefault();
  };
  const onDrop = (e: DragEvent) => {
    const session = e.dataTransfer.getData(sessionMime);
    if (!session) return;
    e.preventDefault();
    setLayout((l) => openWindow(l, ws.id, Number(session), crypto.randomUUID()));
  };

  const focused = ws.focus && ws.columns.flatMap((c) => c.rows).find((w) => w.id === ws.focus);
  return (
    <main className="window-panel" ref={panel} onMouseDownCapture={startLasso} onDragOver={onDragOver} onDrop={onDrop}>
      {focused ? (
        <WindowView {...props} win={focused} />
      ) : (
        <Group
          key={`${ws.id}:${ws.columns.length}`}
          orientation="horizontal"
          defaultLayout={Object.fromEntries(ws.sizes.map((s, i) => [`c${i}`, s]))}
          onLayoutChanged={(l) => setLayout((x) => setColumnSizes(x, ws.id, ws.columns.map((_, i) => l[`c${i}`])))}
        >
          {ws.columns.map((col, c) => (
            <Fragment key={c}>
              {c > 0 && <Separator className="separator vertical" />}
              <Panel id={`c${c}`} minSize={minColumnWidth} style={noScroll}>
                <Group
                  key={col.rows.map((w) => (w.minimized ? "m" : "w")).join("")}
                  orientation="vertical"
                  defaultLayout={Object.fromEntries(col.sizes.map((s, r) => [`r${r}`, s]))}
                  // While a window is minimized its column keeps the saved sizes, so Expand restores them.
                  onLayoutChanged={(l) =>
                    col.rows.some((w) => w.minimized) || setLayout((x) => setRowSizes(x, ws.id, c, col.rows.map((_, r) => l[`r${r}`])))
                  }
                >
                  {col.rows.map((win, r) => (
                    <Fragment key={r}>
                      {r > 0 && <Separator className="separator horizontal" />}
                      <Panel
                        id={`r${r}`}
                        minSize={win.minimized ? minimizedHeight : minRowHeight}
                        maxSize={win.minimized ? minimizedHeight : undefined}
                        style={noScroll}
                      >
                        <WindowView {...props} win={win} />
                      </Panel>
                    </Fragment>
                  ))}
                </Group>
              </Panel>
            </Fragment>
          ))}
        </Group>
      )}
      {lasso && (
        <div
          className="lasso"
          style={{
            left: lasso.rect.left - lasso.left,
            top: lasso.rect.top - lasso.top,
            width: lasso.rect.right - lasso.rect.left,
            height: lasso.rect.bottom - lasso.rect.top,
          }}
        />
      )}
    </main>
  );
}

function WindowView({ win, ws, setLayout, sessions, selection, setSelection, activeWindow, setActiveWindow, pool, epoch }: PanelProps & { win: Win }) {
  const [zone, setZone] = useState<Zone>();
  const session = sessions.get(win.session);
  const name = session?.name ?? `session ${win.session}`;
  const agent = session?.kind === "agent";

  const onDragOver = (e: DragEvent<HTMLElement>) => {
    if (!e.dataTransfer.types.includes(windowMime)) return;
    e.preventDefault();
    e.stopPropagation();
    setZone(zoneAt(e, e.currentTarget));
  };
  const onDrop = (e: DragEvent<HTMLElement>) => {
    const dragged = e.dataTransfer.getData(windowMime);
    if (!dragged) return;
    e.preventDefault();
    e.stopPropagation();
    const z = zoneAt(e, e.currentTarget);
    setZone(undefined);
    setLayout((l) => dropWindow(l, dragged, win.id, z));
  };

  return (
    <section
      role="region"
      aria-label={name}
      data-window-id={win.id}
      data-selected={selection.has(win.id)}
      className={`window${activeWindow === win.id ? " active" : ""}${selection.has(win.id) ? " selected" : ""}`}
      onMouseDown={() => {
        setActiveWindow(win.id);
        setSelection(new Set());
      }}
      onDragOver={onDragOver}
      onDragLeave={() => setZone(undefined)}
      onDrop={onDrop}
    >
      <div className="window-topbar">
        {agent && !win.minimized && (
          <>
            <Button variant="minimal" size="small" icon={<Terminal />} aria-label="Terminal view" title="Terminal" active />
            <Button variant="minimal" size="small" icon={<TaskList />} aria-label="Task view" title="Task (not yet available)" disabled />
            <Button variant="minimal" size="small" icon={<StatsReport />} aria-label="Stats view" title="Stats (not yet available)" disabled />
          </>
        )}
        <span className="window-title">
          {name} · {session ? capitalize(session.state) : "Unknown"}
        </span>
        <Button
          variant="minimal"
          size="small"
          // A closed eye: others are shown. An open eye: this window is the only one shown.
          icon={ws.focus === win.id ? <Eye /> : <EyeClosed />}
          aria-label="Hide others"
          aria-pressed={ws.focus === win.id}
          title={ws.focus === win.id ? "Show others" : "Hide others"}
          active={ws.focus === win.id}
          onClick={() => setLayout((l) => toggleFocus(l, win.id))}
        />
        <span
          className="drag-handle"
          draggable
          aria-label="Move window"
          title="Drag to move"
          onDragStart={(e) => {
            e.dataTransfer.setData(windowMime, win.id);
            e.dataTransfer.effectAllowed = "move";
          }}
        >
          <Drag />
        </span>
        <Button
          variant="minimal"
          size="small"
          icon={win.minimized ? <Expand /> : <Minus />}
          aria-label={win.minimized ? "Expand" : "Minimize"}
          title={win.minimized ? "Expand" : "Minimize"}
          onClick={() => setLayout((l) => toggleMinimize(l, win.id))}
        />
        <Button variant="minimal" size="small" icon={<Xmark />} aria-label="Close window" title="Close window" onClick={() => setLayout((l) => closeWindow(l, win.id))} />
      </div>
      {!win.minimized &&
        (session ? (
          <TerminalView windowId={win.id} session={session} pool={pool} active={activeWindow === win.id} epoch={epoch} />
        ) : (
          <div className="window-missing">The hub does not know this session.</div>
        ))}
      {zone && <div className={`drop-outline ${zone}`} />}
    </section>
  );
}
