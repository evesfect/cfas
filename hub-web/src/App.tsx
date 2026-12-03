import { Button, ButtonGroup, EditableText, Menu, MenuItem, Popover, Tab, Tabs } from "@blueprintjs/core";
import { Group, PagePlus, SidebarCollapse, SidebarExpand, StatsReport, TaskList, Terminal, User, ViewGrid, Xmark } from "iconoir-react/regular";
import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { loadAppearance, loadBackground, saveAppearance, saveBackground, terminalBackground } from "./appearance";
import { connectHub, type Connect, type ServiceHealth, type Session } from "./hubSocket";
import { actionFor } from "./keymap";
import {
  addWorkspace,
  closeWork,
  closeWorkspace,
  moveToWorkspace,
  openWindow,
  openWork,
  renameWorkspace,
  selectTab,
  showSession,
  tabOf,
  windowsOf,
  workTab,
  type Layout,
} from "./layout";
import { loadLayout, saveLayout } from "./persist";
import { Sidebar } from "./Sidebar";
import { TerminalPool } from "./terminalPool";
import { TerminalStreams } from "./terminalStreams";
import { WindowPanel, windowMime } from "./WindowPanel";
import { WorkTab } from "./WorkTab";

const viewModes = [
  { name: "Mixed", icon: <ViewGrid /> },
  { name: "Terminal", icon: <Terminal /> },
  { name: "Task", icon: <TaskList /> },
  { name: "Stats", icon: <StatsReport /> },
];

const hubSocketUrl = () => `${location.protocol === "https:" ? "wss" : "ws"}://${location.host}/ws`;

export function App({ connect = connectHub }: { connect?: Connect }) {
  const [services, setServices] = useState<ServiceHealth[]>([]);
  const [sessions, setSessions] = useState<Session[]>([]);
  const [viewMode, setViewMode] = useState("Mixed");
  const [sidebarOpen, setSidebarOpen] = useState(false);
  const [issuesVersion, setIssuesVersion] = useState(0);
  const [layout, setLayout] = useState<Layout>(() => loadLayout(localStorage));
  const [selection, setSelection] = useState<Set<string>>(new Set());
  const [activeWindow, setActiveWindow] = useState<string>();
  const [renaming, setRenaming] = useState<string>();
  const [epoch, setEpoch] = useState(0);
  const [appearance, setAppearance] = useState(() => loadAppearance(localStorage));
  const [background, setBackground] = useState<string>();
  // Counts workreg events and health changes, so the Work tab reloads after each.
  const [workregChanges, setWorkregChanges] = useState(0);

  const [streams] = useState(() => new TerminalStreams());
  const [pool] = useState(() => new TerminalPool(streams));
  const layoutRef = useRef(layout);
  // Session IDs seen so far; a session that appears later was started while this client was
  // connected and gets a window. Null until the first session list.
  const known = useRef<Set<number> | null>(null);

  useEffect(() => {
    layoutRef.current = layout;
    saveLayout(localStorage, layout);
    pool.keepOnly(new Set(layout.workspaces.flatMap((ws) => windowsOf(ws).map((w) => w.id))));
  }, [layout, pool]);

  useEffect(() => {
    saveAppearance(localStorage, appearance);
    pool.setAppearance(appearance);
  }, [appearance, pool]);

  useEffect(() => pool.listen(window), [pool]);

  const showBackground = useCallback((image: Blob | undefined) => {
    setBackground((old) => {
      if (old) URL.revokeObjectURL(old);
      return image && URL.createObjectURL(image);
    });
  }, []);
  useEffect(() => {
    loadBackground().then((image) => image && showBackground(image));
  }, [showBackground]);
  const changeBackground = async (image: Blob | undefined) => {
    await saveBackground(image);
    showBackground(image);
  };

  useEffect(() => {
    const hub = connect(hubSocketUrl(), {
      onOpen: () => {
        streams.reconnected();
        setEpoch((e) => e + 1);
      },
      onMessage: (m) => {
        switch (m.type) {
          case "health":
            setServices(m.services);
            setWorkregChanges((n) => n + 1);
            break;
          case "event":
            if (m.service === "workreg") setWorkregChanges((n) => n + 1);
            break;
          case "sessions": {
            setSessions(m.sessions);
            const seen = known.current;
            known.current = new Set(m.sessions.map((s) => s.id));
            const fresh = seen ? m.sessions.filter((s) => !seen.has(s.id) && s.state === "running") : [];
            if (fresh.length) setLayout((l) => fresh.reduce((acc, s) => openWindow(acc, acc.active, s.id, crypto.randomUUID()), l));
            break;
          }
          case "output":
            streams.receive(m);
            break;
          case "issues":
            setIssuesVersion((v) => v + 1);
            break;
        }
      },
      // Without the hub, no service's health is known.
      onDisconnect: () => setServices((s) => s.map((h) => ({ ...h, reachable: false, error: "hub disconnected" }))),
    });
    streams.connectTo(hub.send);
    return () => {
      streams.connectTo(() => {});
      hub.stop();
    };
  }, [connect, streams]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const action = actionFor(e);
      if (!action) return;
      // Claimed keys never reach the terminal, which would otherwise read Alt as Escape.
      e.preventDefault();
      e.stopPropagation();
      if (action === "toggleSidebar") setSidebarOpen((open) => !open);
      if (action === "selectAll") {
        const l = layoutRef.current;
        setSelection(new Set(windowsOf(l.workspaces.find((ws) => ws.id === l.active)!).map((w) => w.id)));
      }
    };
    // Capture runs before a focused terminal can take the key.
    window.addEventListener("keydown", onKey, { capture: true });
    return () => window.removeEventListener("keydown", onKey, { capture: true });
  }, []);

  const ws = layout.workspaces.find((w) => w.id === layout.active)!;
  const showSessionWindow = (session: number) => {
    const [next, win] = showSession(layoutRef.current, session, crypto.randomUUID());
    setLayout(next);
    setActiveWindow(win);
  };
  const sessionsById = useMemo(() => new Map(sessions.map((s) => [s.id, s])), [sessions]);

  const style = {
    "--hub-terminal-background": terminalBackground(appearance),
    backgroundImage: background && `url(${background})`,
  } as CSSProperties;

  return (
    <div className={`hub${background ? " has-background" : ""}`} style={style}>
      <nav className="toolbar">
        <ButtonGroup vertical variant="minimal">
          {viewModes.map((m) => (
            <Button
              key={m.name}
              icon={m.icon}
              aria-label={m.name}
              title={m.name}
              active={viewMode === m.name}
              aria-pressed={viewMode === m.name}
              onClick={() => setViewMode(m.name)}
            />
          ))}
        </ButtonGroup>
        <div className="toolbar-separator" />
        {/* Editor priority arrives with validator. */}
        <ButtonGroup vertical variant="minimal">
          <Button icon={<User />} aria-label="User priority" title="User priority" disabled />
          <Button icon={<Group />} aria-label="Agents priority" title="Agents priority" disabled />
        </ButtonGroup>
      </nav>
      <header className="topbar">
        <Tabs id="workspaces" selectedTabId={tabOf(layout)} onChange={(id) => setLayout((l) => selectTab(l, String(id)))}>
          {layout.workspaces.map((w) => (
            <Tab
              key={w.id}
              id={w.id}
              title={
                <span
                  className="workspace-tab"
                  onDoubleClick={() => setRenaming(w.id)}
                  onDragOver={(e) => e.dataTransfer.types.includes(windowMime) && e.preventDefault()}
                  onDrop={(e) => {
                    const win = e.dataTransfer.getData(windowMime);
                    if (win) setLayout((l) => moveToWorkspace(l, win, w.id));
                  }}
                >
                  {renaming === w.id ? (
                    <EditableText
                      isEditing
                      selectAllOnFocus
                      defaultValue={w.name}
                      onConfirm={(name) => {
                        if (name.trim()) setLayout((l) => renameWorkspace(l, w.id, name.trim()));
                        setRenaming(undefined);
                      }}
                      onCancel={() => setRenaming(undefined)}
                    />
                  ) : (
                    w.name
                  )}
                  <Button
                    variant="minimal"
                    size="small"
                    icon={<Xmark width={14} height={14} />}
                    aria-label={`Close ${w.name}`}
                    title="Close workspace (its sessions keep running)"
                    onClick={(e) => {
                      e.stopPropagation();
                      setLayout((l) => closeWorkspace(l, w.id));
                    }}
                  />
                </span>
              }
            />
          ))}
          {layout.work && (
            <Tab
              id={workTab}
              title={
                <span className="workspace-tab">
                  Work
                  <Button
                    variant="minimal"
                    size="small"
                    icon={<Xmark width={14} height={14} />}
                    aria-label="Close Work"
                    title="Close Work"
                    onClick={(e) => {
                      e.stopPropagation();
                      setLayout(closeWork);
                    }}
                  />
                </span>
              }
            />
          )}
        </Tabs>
        <Popover
          placement="bottom-start"
          content={
            <Menu size="small">
              <MenuItem text="New workspace" onClick={() => setLayout((l) => addWorkspace(l))} />
              <MenuItem text="Work" onClick={() => setLayout(openWork)} />
            </Menu>
          }
        >
          <Button variant="minimal" size="small" icon={<PagePlus />} aria-label="New tab" title="New tab" />
        </Popover>
        <div className="topbar-right">
          {services.map((s) => (
            <span
              key={s.name}
              role="img"
              className={`health-dot ${s.reachable ? "reachable" : "unreachable"}`}
              aria-label={`${s.name}: ${s.reachable ? "reachable" : "unreachable"}`}
              title={s.reachable ? `${s.name} at ${s.url}` : `${s.name}: ${s.error ?? "unreachable"}`}
            />
          ))}
          <Button
            variant="minimal"
            size="small"
            icon={sidebarOpen ? <SidebarCollapse /> : <SidebarExpand />}
            aria-label="Toggle sidebar"
            title="Toggle sidebar (Alt+])"
            active={sidebarOpen}
            onClick={() => setSidebarOpen((open) => !open)}
          />
        </div>
      </header>
      {tabOf(layout) === workTab ? (
        <WorkTab changes={workregChanges} sessions={sessions} showSession={showSessionWindow} />
      ) : (
        <WindowPanel
          ws={ws}
          setLayout={setLayout}
          sessions={sessionsById}
          selection={selection}
          setSelection={setSelection}
          activeWindow={activeWindow}
          setActiveWindow={setActiveWindow}
          pool={pool}
          epoch={epoch}
        />
      )}
      {sidebarOpen && (
        <Sidebar
          sessions={sessions}
          issuesVersion={issuesVersion}
          openWindow={(session) => setLayout((l) => openWindow(l, l.active, session, crypto.randomUUID()))}
          showSession={showSessionWindow}
          appearance={appearance}
          setAppearance={setAppearance}
          hasBackground={!!background}
          changeBackground={changeBackground}
        />
      )}
    </div>
  );
}
