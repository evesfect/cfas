import { Alert, Button, Dialog, DialogBody, DialogFooter, FormGroup, InputGroup, Menu, MenuDivider, MenuItem, Popover, Tag, TextArea, Tree, type TreeNodeInfo } from "@blueprintjs/core";
import { EditPencil, MoreHoriz, OpenInBrowser, Plus, Settings, Sparks, Trash } from "iconoir-react/regular";
import { useEffect, useState } from "react";
import {
  addProject,
  assignIssue,
  createIssue,
  listAvailableProjects,
  listIdleSessions,
  listIssues,
  listProjectFields,
  listProjects,
  removeProject,
  updateIssue,
  updateProject,
  type Assignment,
  type GitHubProject,
  type GitHubProjectRef,
  type Issue,
  type IssueList,
  type ProjectField,
  type StatusMap,
  type TaskState,
} from "./api";
import type { Session } from "./hubSocket";
import { loadIssuesProject, saveIssuesProject } from "./persist";
import { Select } from "./SettingsPage";
import { useAction } from "./useAction";

export interface IssuesPageProps {
  /** Changes whenever the hub says the issues or the added Projects changed. */
  issuesVersion: number;
  /** Brings the session's window to the front, opening one if none shows it. */
  showSession: (session: number) => void;
}

const noProject = "";
const allColumns = "";

/** The game repository's open issues, or one added GitHub Project's, filterable by column; assigning one starts an agent on it. */
export function IssuesPage({ issuesVersion, showSession }: IssuesPageProps) {
  const { error, run } = useAction();
  const [projects, setProjects] = useState<GitHubProject[]>([]);
  const [selected, setSelected] = useState(() => loadIssuesProject(localStorage));
  const [list, setList] = useState<IssueList>();
  const [filter, setFilter] = useState(allColumns);
  const [idle, setIdle] = useState<Session[]>([]);
  const [editing, setEditing] = useState<Issue | "new">();
  const [dialog, setDialog] = useState<"add" | "settings" | "remove">();
  const project = projects.find((p) => p.id === selected);

  useEffect(
    () =>
      run(() =>
        listProjects().then((ps) => {
          setProjects(ps);
          // A Project removed elsewhere is no longer shown.
          const shown = ps.some((p) => p.id === selected) ? selected : undefined;
          return listIssues(shown).then(setList);
        }),
      ),
    [issuesVersion, selected], // eslint-disable-line react-hooks/exhaustive-deps
  );
  const select = (id: number | undefined) => {
    saveIssuesProject(localStorage, id);
    setSelected(id);
    setFilter(allColumns);
  };

  // A new session's window opens when the hub announces the session; an idle one already exists.
  const assign = (issue: number, a: Assignment) => run(() => assignIssue(issue, a).then((s) => a.session !== undefined && showSession(s.id)));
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
  const projectMenu = (
    <Menu size="small">
      <MenuItem icon={<Plus />} text="Add project…" onClick={() => setDialog("add")} />
      {project && <MenuItem icon={<Settings />} text="Settings…" onClick={() => setDialog("settings")} />}
      {project && <MenuItem icon={<OpenInBrowser />} text="Open on GitHub" href={project.url} target="_blank" rel="noreferrer" />}
      {project && <MenuItem icon={<Trash />} text="Remove" intent="danger" onClick={() => setDialog("remove")} />}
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
        {is.column && <Tag minimal>{is.column}</Tag>}
        <Popover content={issueMenu(is)} placement="bottom-end" onOpening={() => listIdleSessions().then(setIdle, () => setIdle([]))}>
          <Button variant="minimal" size="small" icon={<MoreHoriz />} aria-label={`Actions for #${is.number}`} />
        </Popover>
      </>
    ),
  });
  const shown = list?.issues.filter((is) => filter === allColumns || is.column === filter) ?? [];

  return (
    <>
      <div className="page-header">
        <p className="section-label">Issues</p>
        <Button size="small" intent="primary" icon={<Plus />} text="New" disabled={!list} onClick={() => setEditing("new")} />
      </div>
      <div className="page-header">
        <Select
          id="issue-project"
          value={project ? String(project.id) : noProject}
          options={[{ label: "No project", value: noProject }, ...projects.map((p) => ({ label: p.title, value: String(p.id) }))]}
          onChange={(v) => select(v === noProject ? undefined : Number(v))}
        />
        <Popover content={projectMenu} placement="bottom-end">
          <Button variant="minimal" size="small" icon={<MoreHoriz />} aria-label="Project actions" />
        </Popover>
      </div>
      {project && list && list.columns.length > 0 && (
        <Select
          id="issue-column"
          value={filter}
          options={[{ label: "Every column", value: allColumns }, ...list.columns.map((c) => ({ label: c, value: c }))]}
          onChange={setFilter}
        />
      )}
      {list?.syncError && <p className="page-error">Sync: {list.syncError}</p>}
      {error && <p className="page-error">{error}</p>}
      {list && (shown.length ? <Tree className="session-tree" contents={shown.map(node)} /> : <p className="hint">No open issues here.</p>)}
      {list && editing && (
        <IssueDialog issue={editing === "new" ? undefined : editing} project={project} columns={project ? list.columns : []} close={() => setEditing(undefined)} />
      )}
      {dialog === "add" && <AddProjectDialog added={projects} select={select} close={() => setDialog(undefined)} />}
      {dialog === "settings" && project && <ProjectSettingsDialog project={project} close={() => setDialog(undefined)} />}
      <Alert
        isOpen={dialog === "remove" && !!project}
        intent="danger"
        icon={<Trash />}
        confirmButtonText="Remove"
        cancelButtonText="Cancel"
        onCancel={() => setDialog(undefined)}
        onConfirm={() => project && run(() => removeProject(project.id).then(() => (select(undefined), setDialog(undefined))))}
      >
        Remove {project?.title} from the hub? Nothing changes on GitHub.
      </Alert>
    </>
  );
}

/** Creates an issue, or edits one, with one API call; with a Project, in one of its columns. */
function IssueDialog({ issue, project, columns, close }: { issue?: Issue; project?: GitHubProject; columns: string[]; close: () => void }) {
  const { error, run } = useAction();
  const [title, setTitle] = useState(issue?.title ?? "");
  const [body, setBody] = useState(issue?.body ?? "");
  const [column, setColumn] = useState(issue?.column ?? columns[0] ?? "");
  const inProject = project && { project: project.id };
  const save = () =>
    run(() =>
      (issue
        ? updateIssue(issue.number, {
            ...(title !== issue.title && { title }),
            ...(body !== issue.body && { body }),
            ...(column && column !== (issue.column ?? "") && { ...inProject, column }),
          })
        : createIssue({ title, body, ...inProject, ...(column && { column }) })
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
          {columns.length > 0 && (
            <FormGroup label={`Column in ${project?.title}`} labelFor="issue-new-column">
              <Select id="issue-new-column" value={column} options={columns.map((c) => ({ label: c, value: c }))} onChange={setColumn} />
            </FormGroup>
          )}
          {error && <p className="page-error">{error}</p>}
        </DialogBody>
        <DialogFooter actions={<Button size="small" type="submit" intent="primary" text={issue ? "Save" : "Create"} disabled={!title.trim()} />} />
      </form>
    </Dialog>
  );
}

const sameProject = (a: GitHubProjectRef, b: GitHubProjectRef) => a.owner === b.owner && a.org === b.org && a.number === b.number;

/** Lists the Projects GitHub has for the user and their organizations; choosing one adds it with one API call. */
function AddProjectDialog({ added, select, close }: { added: GitHubProject[]; select: (id: number) => void; close: () => void }) {
  const { error, run } = useAction();
  const [available, setAvailable] = useState<GitHubProjectRef[]>();
  useEffect(() => run(() => listAvailableProjects().then(setAvailable)), []); // eslint-disable-line react-hooks/exhaustive-deps
  const addable = available?.filter((a) => !added.some((p) => sameProject(a, p)));
  return (
    <Dialog isOpen title="Add project" onClose={close}>
      <DialogBody>
        {addable &&
          (addable.length ? (
            <Menu size="small">
              {addable.map((a) => (
                <MenuItem
                  key={a.url}
                  text={a.title}
                  label={a.owner}
                  onClick={() => run(() => addProject({ owner: a.owner, org: a.org, number: a.number }).then((p) => (select(p.id), close())))}
                />
              ))}
            </Menu>
          ) : (
            <p className="hint">Every Project GitHub has for you is added.</p>
          ))}
        {error && <p className="page-error">{error}</p>}
      </DialogBody>
    </Dialog>
  );
}

const taskStates: Record<TaskState, string> = {
  implementing: "Implementing",
  blocked: "Blocked",
  failed: "Failed",
  "awaiting-test": "Awaiting test",
  testing: "Testing",
  "awaiting-approval": "Awaiting approval",
  done: "Done",
  released: "Released",
};
const unchanged = "";

/** Chooses the field that holds a Project's columns and the column each task state moves an issue to, saved with one API call. */
function ProjectSettingsDialog({ project, close }: { project: GitHubProject; close: () => void }) {
  const { error, run } = useAction();
  const [fields, setFields] = useState<ProjectField[]>();
  const [field, setField] = useState(project.statusField);
  const [map, setMap] = useState<StatusMap>(project.statusMap);
  useEffect(() => run(() => listProjectFields(project.id).then(setFields)), []); // eslint-disable-line react-hooks/exhaustive-deps
  const options = fields?.find((f) => f.id === field)?.options ?? [];
  const save = () => run(() => updateProject(project.id, { ...(field !== undefined && { statusField: field }), statusMap: map }).then(close));
  return (
    <Dialog isOpen title={`${project.title} settings`} onClose={close}>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          save();
        }}
      >
        <DialogBody>
          {fields && (
            <FormGroup label="Columns" labelFor="project-field" helperText="The single-select field whose options are the Project's columns.">
              <Select
                id="project-field"
                value={field === undefined ? "" : String(field)}
                options={[...(field === undefined ? [{ label: "Choose a field", value: "" }] : []), ...fields.map((f) => ({ label: f.name, value: String(f.id) }))]}
                onChange={(v) => {
                  setField(Number(v));
                  setMap({}); // option IDs belong to a field
                }}
              />
            </FormGroup>
          )}
          {options.length > 0 &&
            (Object.keys(taskStates) as TaskState[]).map((state) => (
              <FormGroup key={state} inline label={taskStates[state]} labelFor={`map-${state}`}>
                <Select
                  id={`map-${state}`}
                  value={map[state] ?? unchanged}
                  options={[{ label: "Don't change", value: unchanged }, ...options.map((o) => ({ label: o.name, value: o.id }))]}
                  onChange={(v) => {
                    const { [state]: _, ...rest } = map; // eslint-disable-line @typescript-eslint/no-unused-vars
                    setMap(v === unchanged ? rest : { ...rest, [state]: v });
                  }}
                />
              </FormGroup>
            ))}
          {error && <p className="page-error">{error}</p>}
        </DialogBody>
        <DialogFooter actions={<Button size="small" type="submit" intent="primary" text="Save" disabled={field === undefined} />} />
      </form>
    </Dialog>
  );
}
