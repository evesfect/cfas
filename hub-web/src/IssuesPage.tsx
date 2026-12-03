import { Button, Dialog, DialogBody, DialogFooter, FormGroup, InputGroup, Menu, MenuDivider, MenuItem, Popover, Tag, TextArea, Tree, type TreeNodeInfo } from "@blueprintjs/core";
import { EditPencil, MoreHoriz, OpenInBrowser, Plus, Sparks } from "iconoir-react/regular";
import { useEffect, useState } from "react";
import { assignIssue, createIssue, listIdleSessions, listIssues, updateIssue, type Assignment, type Issue, type IssueList } from "./api";
import type { Session } from "./hubSocket";
import { Select } from "./SettingsPage";
import { useAction } from "./useAction";

export interface IssuesPageProps {
  /** Changes whenever the hub says the issues changed. */
  issuesVersion: number;
  /** Opens a window on the session in the active workspace. */
  openWindow: (session: number) => void;
}

const allStatuses = "";

/** The game repository's open issues, filterable by Project Status; assigning one starts an agent on it. */
export function IssuesPage({ issuesVersion, openWindow }: IssuesPageProps) {
  const { error, run } = useAction();
  const [list, setList] = useState<IssueList>();
  const [filter, setFilter] = useState(allStatuses);
  const [idle, setIdle] = useState<Session[]>([]);
  const [editing, setEditing] = useState<Issue | "new">();
  useEffect(() => run(() => listIssues().then(setList)), [issuesVersion]); // eslint-disable-line react-hooks/exhaustive-deps

  // A new session's window opens when the hub announces the session; an idle one already exists.
  const assign = (issue: number, a: Assignment) => run(() => assignIssue(issue, a).then((s) => a.session !== undefined && openWindow(s.id)));
  const issueMenu = (is: Issue) => (
    <Menu size="small">
      <MenuDivider title="Assign to" />
      <MenuItem icon={<Sparks />} text="New Claude" onClick={() => assign(is.number, { agent: "claude" })} />
      <MenuItem icon={<Sparks />} text="New Codex" onClick={() => assign(is.number, { agent: "codex" })} />
      {idle.map((s) => (
        <MenuItem key={s.id} icon={<Sparks />} text={s.name} label="idle" onClick={() => assign(is.number, { session: s.id })} />
      ))}
      <MenuDivider />
      <MenuItem icon={<EditPencil />} text="Edit…" onClick={() => setEditing(is)} />
      <MenuItem icon={<OpenInBrowser />} text="Open on GitHub" href={is.url} target="_blank" rel="noreferrer" />
    </Menu>
  );

  const node = (is: Issue): TreeNodeInfo<Issue> => ({
    id: is.number,
    nodeData: is,
    label: (
      <span title={is.title}>
        #{is.number} {is.title}
      </span>
    ),
    secondaryLabel: (
      <>
        {is.status && <Tag minimal>{is.status}</Tag>}
        <Popover content={issueMenu(is)} placement="bottom-end" onOpening={() => listIdleSessions().then(setIdle, () => setIdle([]))}>
          <Button variant="minimal" size="small" icon={<MoreHoriz />} aria-label={`Actions for #${is.number}`} />
        </Popover>
      </>
    ),
  });
  const shown = list?.issues.filter((is) => filter === allStatuses || is.status === filter) ?? [];

  return (
    <>
      <div className="page-header">
        <p className="section-label">Issues</p>
        <Button size="small" intent="primary" icon={<Plus />} text="New" disabled={!list} onClick={() => setEditing("new")} />
      </div>
      {list && (
        <Select
          id="issue-status"
          value={filter}
          options={[{ label: "Every Status", value: allStatuses }, ...list.statuses.map((s) => ({ label: s, value: s }))]}
          onChange={setFilter}
        />
      )}
      {list?.syncError && <p className="page-error">Status sync: {list.syncError}</p>}
      {error && <p className="page-error">{error}</p>}
      {list && (shown.length ? <Tree className="session-tree" contents={shown.map(node)} /> : <p className="hint">No open issues with this Status.</p>)}
      {list && editing && <IssueDialog issue={editing === "new" ? undefined : editing} statuses={list.statuses} close={() => setEditing(undefined)} />}
    </>
  );
}

/** Creates an issue, or edits one, with one API call. */
function IssueDialog({ issue, statuses, close }: { issue?: Issue; statuses: string[]; close: () => void }) {
  const { error, run } = useAction();
  const [title, setTitle] = useState(issue?.title ?? "");
  const [body, setBody] = useState(issue?.body ?? "");
  const [status, setStatus] = useState(issue?.status ?? statuses[0] ?? "");
  const save = () =>
    run(() =>
      (issue
        ? updateIssue(issue.number, {
            ...(title !== issue.title && { title }),
            ...(body !== issue.body && { body }),
            ...(status !== (issue.status ?? "") && { status }),
          })
        : createIssue({ title, body, ...(status && { status }) })
      ).then(close),
    );
  return (
    <Dialog isOpen title={issue ? `Edit #${issue.number}` : "New issue"} onClose={close}>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          save();
        }}
      >
        <DialogBody>
          <FormGroup label="Title" labelFor="issue-title">
            <InputGroup id="issue-title" size="small" value={title} onChange={(e) => setTitle(e.target.value)} />
          </FormGroup>
          <FormGroup label="Body" labelFor="issue-body">
            <TextArea id="issue-body" fill rows={8} value={body} onChange={(e) => setBody(e.target.value)} />
          </FormGroup>
          <FormGroup label="Status" labelFor="issue-new-status">
            <Select id="issue-new-status" value={status} options={statuses.map((s) => ({ label: s, value: s }))} onChange={setStatus} />
          </FormGroup>
          {error && <p className="page-error">{error}</p>}
        </DialogBody>
        <DialogFooter actions={<Button size="small" type="submit" intent="primary" text={issue ? "Save" : "Create"} disabled={!title.trim()} />} />
      </form>
    </Dialog>
  );
}
