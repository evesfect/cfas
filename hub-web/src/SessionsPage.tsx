import { Button, EditableText, Menu, MenuDivider, MenuItem, Popover, showContextMenu, Tag, Tree, type TreeNodeInfo } from "@blueprintjs/core";
import { EditPencil, MoreHoriz, OpenNewWindow, Plus, Sparks, Terminal, XmarkCircle } from "iconoir-react/regular";
import { useEffect, useState } from "react";
import { createSession, killSession, listShells, renameSession, type NewSession, type ShellCommand } from "./api";
import type { Session } from "./hubSocket";
import { useAction } from "./useAction";
import { sessionMime } from "./WindowPanel";

export interface SessionsPageProps {
  sessions: Session[];
  /** Opens a window on the session in the active workspace. */
  openWindow: (session: number) => void;
}

const stateIntent = { running: "success", exited: "none", crashed: "danger" } as const;

/** Every session, agents and shells apart; drag one onto the window panel to open a window. */
export function SessionsPage({ sessions, openWindow }: SessionsPageProps) {
  const { error, run } = useAction();
  const [shells, setShells] = useState<ShellCommand[]>([]);
  const [renaming, setRenaming] = useState<number>();
  useEffect(() => {
    listShells()
      .then(setShells)
      .catch(() => {});
  }, []);

  const start = (s: NewSession) => run(() => createSession(s));
  const newMenu = (
    <Menu size="small">
      <MenuItem icon={<Sparks />} text="Claude" onClick={() => start({ kind: "agent", agent: "claude" })} />
      <MenuItem icon={<Sparks />} text="Codex" onClick={() => start({ kind: "agent", agent: "codex" })} />
      <MenuDivider title="Shell" />
      <MenuItem icon={<Terminal />} text="Default shell" onClick={() => start({ kind: "shell" })} />
      {shells.map((sh) => (
        <MenuItem key={sh.name} icon={<Terminal />} text={sh.name} onClick={() => start({ kind: "shell", shell: sh.command })} />
      ))}
    </Menu>
  );

  const sessionMenu = (s: Session) => (
    <Menu size="small">
      <MenuItem icon={<OpenNewWindow />} text="Open window" onClick={() => openWindow(s.id)} />
      <MenuItem icon={<EditPencil />} text="Rename" onClick={() => setRenaming(s.id)} />
      <MenuDivider />
      <MenuItem
        icon={<XmarkCircle />}
        text="Terminate"
        intent="danger"
        disabled={s.state !== "running"}
        onClick={() => run(() => killSession(s.id))}
      />
    </Menu>
  );

  const node = (s: Session): TreeNodeInfo<Session> => ({
    id: s.id,
    nodeData: s,
    icon: s.kind === "agent" ? <Sparks /> : <Terminal />,
    label:
      renaming === s.id ? (
        <EditableText
          isEditing
          selectAllOnFocus
          defaultValue={s.name}
          onConfirm={(name) => {
            setRenaming(undefined);
            if (name.trim() && name !== s.name) run(() => renameSession(s.id, name.trim()));
          }}
          onCancel={() => setRenaming(undefined)}
        />
      ) : (
        <span
          className="session-row"
          draggable
          title={`${s.participant} · drag onto the window panel to open a window`}
          onDragStart={(e) => {
            e.dataTransfer.setData(sessionMime, String(s.id));
            e.dataTransfer.effectAllowed = "copy";
          }}
        >
          {s.name}
        </span>
      ),
    secondaryLabel: (
      <>
        <Tag minimal intent={stateIntent[s.state]}>
          {s.state}
          {s.exitCode !== undefined && s.state === "crashed" ? ` (${s.exitCode})` : ""}
        </Tag>
        <Popover content={sessionMenu(s)} placement="bottom-end">
          <Button variant="minimal" size="small" icon={<MoreHoriz />} aria-label={`Actions for ${s.name}`} />
        </Popover>
      </>
    ),
  });

  const group = (id: string, label: string, list: Session[]): TreeNodeInfo<Session> => ({
    id,
    label: <span className="section-label">{label}</span>,
    hasCaret: false,
    isExpanded: true,
    childNodes: list.map(node),
  });
  const newest = [...sessions].reverse();
  const groups = [
    group("agents", "Agents", newest.filter((s) => s.kind === "agent")),
    group("shells", "Shells", newest.filter((s) => s.kind === "shell")),
  ].filter((g) => g.childNodes!.length);

  return (
    <>
      <div className="page-header">
        <p className="section-label">Sessions</p>
        <Popover content={newMenu} placement="bottom-end">
          <Button size="small" intent="primary" icon={<Plus />} text="New" />
        </Popover>
      </div>
      {error && <p className="page-error">{error}</p>}
      {groups.length ? (
        <Tree
          className="session-tree"
          contents={groups}
          onNodeDoubleClick={(n) => n.nodeData && openWindow(n.nodeData.id)}
          onNodeContextMenu={(n, _, e) => {
            if (!n.nodeData) return;
            e.preventDefault();
            showContextMenu({ content: sessionMenu(n.nodeData), targetOffset: { left: e.clientX, top: e.clientY } });
          }}
        />
      ) : (
        <p className="hint">No sessions yet. Start one with New.</p>
      )}
      <p className="hint">Drag a session onto the window panel, or double-click it, to open a window.</p>
    </>
  );
}
