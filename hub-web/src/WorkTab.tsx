import {
  Button,
  Callout,
  Checkbox,
  Dialog,
  DialogBody,
  DialogFooter,
  Drawer,
  FormGroup,
  HTMLSelect,
  HTMLTable,
  InputGroup,
  Menu,
  MenuDivider,
  MenuItem,
  Popover,
  Radio,
  RadioGroup,
  Switch,
  Tag,
  TextArea,
} from "@blueprintjs/core";
import { ChatLines, Check, ClockRotateRight, LogOut, MinusCircle, MoreHoriz, OpenNewWindow, PageSearch, Plus, Repeat, Search, Xmark } from "iconoir-react/regular";
import { useEffect, useState, type ReactNode } from "react";
import { ApiError } from "./api";
import type { Session } from "./hubSocket";
import { useAction } from "./useAction";
import { actionsFor, agentSession, waitingFor, type AuditReport, type Conflict, type Hold, type ScopeMode, type Task, type TaskEvent } from "./work";
import * as workreg from "./workApi";

export interface WorkTabProps {
  /** Changes whenever workreg sends an event, so the tab reloads what it shows. */
  changes: number;
  sessions: Session[];
  /** Brings a window showing the session to the front. */
  showSession: (session: number) => void;
}

/** A dialog that collects what one action needs before its call. */
type Form = { kind: "claim" } | { kind: "scope" | "answer" | "reject" | "recover" | "release"; task: Task };

const list = (s: string) =>
  s
    .split(",")
    .map((p) => p.trim())
    .filter(Boolean);

/** The Work tab (HUB-UI-PLAN.md §3): workreg's tasks and holds, and the human actions on them. */
export function WorkTab({ changes, sessions, showSession }: WorkTabProps) {
  const { error, run } = useAction();
  const [showFinished, setShowFinished] = useState(false);
  const [tasks, setTasks] = useState<Task[]>([]);
  const [holds, setHolds] = useState<Hold[]>([]);
  const [loadError, setLoadError] = useState<string>();
  const [form, setForm] = useState<Form>();
  const [report, setReport] = useState<{ task?: string; report: AuditReport }>();
  const [history, setHistory] = useState<{ task: string; events: TaskEvent[] }>();
  const [path, setPath] = useState("");
  const [owner, setOwner] = useState<string>();

  useEffect(() => {
    let live = true;
    workreg
      .listTasks(showFinished)
      .then((t) => live && (setTasks(t), setLoadError(undefined)))
      .catch((e: Error) => live && setLoadError(e.message));
    return () => {
      live = false;
    };
  }, [changes, showFinished]);

  useEffect(() => {
    let live = true;
    workreg
      .listHolds()
      .then((h) => live && setHolds(h))
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [changes]);

  const runAudit = (task?: string) => run(() => workreg.audit(task).then((r) => setReport({ task, report: r })));

  const taskMenu = (t: Task) => {
    const actions = actionsFor(t);
    const item = (action: (typeof actions)[number], node: ReactNode) => actions.includes(action) && node;
    return (
      <Menu size="small">
        {item("approve", <MenuItem icon={<Check />} text="Approve" onClick={() => run(() => workreg.approve(t.id))} />)}
        {item("reject", <MenuItem icon={<Xmark />} text="Reject…" onClick={() => setForm({ kind: "reject", task: t })} />)}
        {item("answer", <MenuItem icon={<ChatLines />} text="Answer…" onClick={() => setForm({ kind: "answer", task: t })} />)}
        {item("scope", <MenuItem icon={<Plus />} text="Add scope…" onClick={() => setForm({ kind: "scope", task: t })} />)}
        {item(
          "scope",
          <>
            <MenuDivider title="Remove scope" />
            {t.scope.map((s) => (
              <MenuItem
                key={s.glob}
                icon={<MinusCircle />}
                text={`Remove ${s.glob}`}
                onClick={() => run(() => workreg.changeScope(t.id, { remove: [s.glob] }))}
              />
            ))}
            <MenuDivider />
          </>,
        )}
        {item("recover", <MenuItem icon={<Repeat />} text="Recover…" intent={t.stale ? "warning" : "none"} onClick={() => setForm({ kind: "recover", task: t })} />)}
        {item("release", <MenuItem icon={<LogOut />} text="Release…" intent="danger" onClick={() => setForm({ kind: "release", task: t })} />)}
        {item("audit", <MenuItem icon={<PageSearch />} text="Audit" onClick={() => runAudit(t.id)} />)}
        {item(
          "history",
          <MenuItem
            icon={<ClockRotateRight />}
            text="History"
            onClick={() => run(() => workreg.taskHistory(t.id).then((events) => setHistory({ task: t.id, events })))}
          />,
        )}
      </Menu>
    );
  };

  const ownerCell = (t: Task) => {
    const s = agentSession(sessions, t.owner);
    return s ? (
      <Button
        variant="minimal"
        size="small"
        endIcon={<OpenNewWindow width={12} height={12} />}
        text={t.owner}
        aria-label={`Show ${t.owner}'s window`}
        title="Show this session's window"
        onClick={() => showSession(s.id)}
      />
    ) : (
      t.owner
    );
  };

  return (
    <div className="work-tab">
      <div className="page-header">
        <p className="section-label">Tasks</p>
        <Switch className="work-switch" label="Show finished" checked={showFinished} onChange={() => setShowFinished((s) => !s)} />
        <InputGroup
          size="small"
          aria-label="Path"
          placeholder="Owner of a path…"
          value={path}
          onChange={(e) => setPath(e.target.value)}
          rightElement={
            <Button
              variant="minimal"
              size="small"
              icon={<Search />}
              aria-label="Find owner"
              disabled={!path.trim()}
              onClick={() =>
                run(() => workreg.ownerOf(path.trim()).then((r) => setOwner(r.owner ? `${r.path}: ${r.owner.id} #${r.owner.issue} ${r.owner.owner}` : `${r.path}: no owner`)))
              }
            />
          }
        />
        <Button size="small" icon={<PageSearch />} text="Run audit" onClick={() => runAudit()} />
        <Button size="small" intent="primary" icon={<Plus />} text="Claim…" onClick={() => setForm({ kind: "claim" })} />
      </div>
      {loadError && <Callout intent="danger" compact>{`Tasks unavailable: ${loadError}`}</Callout>}
      {error && <p className="page-error">{error}</p>}
      {owner && <p className="hint">{owner}</p>}
      {tasks.length ? (
        <HTMLTable compact className="work-table">
          <thead>
            <tr>
              <th>Task</th>
              <th>Issue</th>
              <th>Owner</th>
              <th>State</th>
              <th>Waiting for</th>
              <th>Scope</th>
              <th>Notes</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {tasks.map((t) => (
              <tr key={t.id}>
                <td>{t.id}</td>
                <td>#{t.issue}</td>
                <td>{ownerCell(t)}</td>
                <td>
                  <Tag minimal className={`task-state state-${t.state}`}>
                    {t.state}
                  </Tag>
                </td>
                <td>{waitingFor(t)}</td>
                <td className="work-scope">
                  {t.scope.map((s) => (
                    <Tag key={s.glob} minimal title={s.system && `system ${s.system}`}>
                      <span className="scope-mode">{s.mode}</span> {s.glob}
                    </Tag>
                  ))}
                </td>
                <td>
                  {t.stale && (
                    <Tag minimal intent="warning" title="Nothing in its scope has changed for a while; a human can recover it">
                      stale
                    </Tag>
                  )}
                  {t.state === "blocked" && t.blocker && (
                    <span className="work-blocker">
                      {t.blocker.kind === "question" ? "Asks: " : "Blocked: "}
                      {t.blocker.text}
                    </span>
                  )}
                </td>
                <td>
                  <Popover content={taskMenu(t)} placement="bottom-end">
                    <Button variant="minimal" size="small" icon={<MoreHoriz />} aria-label={`Actions for ${t.id}`} />
                  </Popover>
                </td>
              </tr>
            ))}
          </tbody>
        </HTMLTable>
      ) : (
        !loadError && <p className="hint">No {showFinished ? "" : "active "}tasks.</p>
      )}

      <div className="page-header">
        <p className="section-label">Write-holds</p>
      </div>
      {holds.length ? (
        <HTMLTable compact className="work-table">
          <thead>
            <tr>
              <th>Paths</th>
              <th>Reason</th>
              <th>Placed by</th>
              <th>Exempt</th>
              <th>Until</th>
            </tr>
          </thead>
          <tbody>
            {holds.map((h) => (
              <tr key={h.id}>
                <td>{h.paths.join(", ")}</td>
                <td>{h.reason}</td>
                <td>{h.placedBy}</td>
                <td>{h.exemptTasks?.join(", ")}</td>
                <td>{new Date(h.expiresAt).toLocaleString()}</td>
              </tr>
            ))}
          </tbody>
        </HTMLTable>
      ) : (
        <p className="hint">No write-holds.</p>
      )}

      {report && (
        <>
          <div className="page-header">
            <p className="section-label">
              Audit {report.task ? `of ${report.task}` : "of all changed files"}
              <span className="section-note"> · from git status, when run</span>
            </p>
            <Button variant="minimal" size="small" icon={<Xmark />} aria-label="Close audit" onClick={() => setReport(undefined)} />
          </div>
          {report.report.files.length ? (
            <HTMLTable compact className="work-table">
              <thead>
                <tr>
                  <th>File</th>
                  <th>Status</th>
                  <th>Task</th>
                  <th>Edited by</th>
                </tr>
              </thead>
              <tbody>
                {report.report.files.map((f) => (
                  <tr key={f.path}>
                    <td>{f.path}</td>
                    <td>
                      <Tag minimal intent={f.status === "owned" ? "none" : f.status === "foreign" ? "warning" : "danger"}>{f.status}</Tag>
                    </td>
                    <td>{f.task && `${f.task.id} #${f.task.issue}`}</td>
                    <td>{f.editedBy}</td>
                  </tr>
                ))}
              </tbody>
            </HTMLTable>
          ) : (
            <p className="hint">No changed files.</p>
          )}
        </>
      )}

      <Drawer isOpen={!!history} size="40%" title={history && `History of ${history.task}`} onClose={() => setHistory(undefined)}>
        <HTMLTable compact className="work-table">
          <tbody>
            {history?.events.map((e) => (
              <tr key={e.seq}>
                <td>{new Date(e.ts).toLocaleString()}</td>
                <td>{e.type}</td>
                <td className="work-event-data">{JSON.stringify(e.data)}</td>
              </tr>
            ))}
          </tbody>
        </HTMLTable>
      </Drawer>

      {form && <ActionDialog form={form} close={() => setForm(undefined)} />}
    </div>
  );
}

/** The dialog for one action; its submit makes that action's one call and closes on success. */
function ActionDialog({ form, close }: { form: Form; close: () => void }) {
  const { error, run } = useAction();
  const [text, setText] = useState("");
  const [issue, setIssue] = useState("");
  const [systems, setSystems] = useState("");
  const [paths, setPaths] = useState("");
  const [mode, setMode] = useState<ScopeMode>("write");
  const [override, setOverride] = useState(false);
  const [conflicts, setConflicts] = useState<Conflict[]>();
  const [releaseIt, setReleaseIt] = useState(false);
  const [keepFiles, setKeepFiles] = useState(false);

  const submit = (call: () => Promise<unknown>) =>
    run(() =>
      call().then(close, (e: unknown) => {
        // A scope conflict names the holders, so the owner can choose to override.
        const found = e instanceof ApiError && (e.body as { conflicts?: Conflict[] } | null)?.conflicts;
        if (found) setConflicts(found);
        throw e;
      }),
    );

  const claimRequest = () => {
    const s = list(systems);
    const p = list(paths);
    return { issue: Number(issue), ...(s.length ? { systems: s } : {}), ...(p.length ? { paths: p } : {}), mode };
  };

  const scopeFields = (
    <>
      <FormGroup label="Systems" labelFor="work-systems" helperText="Comma-separated, from orchestration.yaml">
        <InputGroup id="work-systems" value={systems} onChange={(e) => setSystems(e.target.value)} />
      </FormGroup>
      <FormGroup label="Paths" labelFor="work-paths" helperText="Comma-separated path globs">
        <InputGroup id="work-paths" value={paths} onChange={(e) => setPaths(e.target.value)} />
      </FormGroup>
      <FormGroup label="Mode" labelFor="work-mode">
        <HTMLSelect id="work-mode" value={mode} options={["write", "exclusive", "read"]} onChange={(e) => setMode(e.target.value as ScopeMode)} />
      </FormGroup>
      {conflicts && (
        <Callout intent={conflicts.length ? "warning" : "success"} compact>
          {conflicts.length ? (
            <>
              {conflicts.map((c) => (
                <div key={`${c.glob} ${c.task.id}`}>{`${c.glob} overlaps ${c.otherGlob} of ${c.task.id} (#${c.task.issue}, ${c.task.owner})`}</div>
              ))}
              <Checkbox label="Override conflicts" checked={override} onChange={() => setOverride((o) => !o)} />
            </>
          ) : (
            "No conflicts."
          )}
        </Callout>
      )}
    </>
  );

  let title: string, body: ReactNode, footer: ReactNode;
  switch (form.kind) {
    case "claim":
      title = "Claim an issue";
      body = (
        <>
          <FormGroup label="Issue" labelFor="work-issue">
            <InputGroup id="work-issue" type="number" min={1} value={issue} onChange={(e) => setIssue(e.target.value)} />
          </FormGroup>
          {scopeFields}
        </>
      );
      footer = (
        <>
          <Button text="Check conflicts" onClick={() => run(() => workreg.checkConflicts(claimRequest()).then((r) => setConflicts(r.conflicts)))} />
          <Button intent="primary" text="Claim" onClick={() => submit(() => workreg.claim({ ...claimRequest(), force: override }))} />
        </>
      );
      break;
    case "scope": {
      const { task } = form;
      title = `Add to ${task.id}'s scope`;
      body = scopeFields;
      footer = (
        <Button
          intent="primary"
          text="Add"
          onClick={() => {
            const s = list(systems);
            submit(() =>
              workreg.changeScope(task.id, {
                add: list(paths).map((glob) => ({ glob, mode })),
                ...(s.length ? { addSystems: s } : {}),
                force: override,
              }),
            );
          }}
        />
      );
      break;
    }
    case "answer": {
      const { task } = form;
      const question = task.blocker?.kind === "question";
      title = question ? `Answer ${task.id}` : `Unblock ${task.id}`;
      body = (
        <>
          <p>{task.blocker?.text}</p>
          {question && (
            <FormGroup label="Answer" labelFor="work-answer">
              <TextArea id="work-answer" fill autoResize value={text} onChange={(e) => setText(e.target.value)} />
            </FormGroup>
          )}
        </>
      );
      footer = <Button intent="primary" text="Unblock" onClick={() => submit(() => workreg.unblock(task.id, text.trim()))} />;
      break;
    }
    case "reject": {
      const { task } = form;
      title = `Reject ${task.id}`;
      body = (
        <FormGroup label="Feedback" labelFor="work-feedback" helperText="What the agent must fix">
          <TextArea id="work-feedback" fill autoResize value={text} onChange={(e) => setText(e.target.value)} />
        </FormGroup>
      );
      footer = <Button intent="danger" text="Reject" disabled={!text.trim()} onClick={() => submit(() => workreg.reject(task.id, text.trim()))} />;
      break;
    }
    case "recover": {
      const { task } = form;
      title = `Recover ${task.id}`;
      body = (
        <>
          <RadioGroup selectedValue={releaseIt ? "release" : "to"} onChange={(e) => setReleaseIt(e.currentTarget.value === "release")}>
            <Radio label="Hand over to" value="to" />
            <Radio label="Release it" value="release" />
          </RadioGroup>
          {releaseIt ? (
            <Checkbox label="Keep changed files" checked={keepFiles} onChange={() => setKeepFiles((k) => !k)} />
          ) : (
            <FormGroup label="Participant" labelFor="work-to" helperText="For example claude:4 or human:eve">
              <InputGroup id="work-to" value={text} onChange={(e) => setText(e.target.value)} />
            </FormGroup>
          )}
        </>
      );
      footer = (
        <Button
          intent="primary"
          text="Recover"
          onClick={() => submit(() => workreg.recover(task.id, releaseIt ? { release: true, keepFiles } : { to: text.trim() }))}
        />
      );
      break;
    }
    case "release": {
      const { task } = form;
      title = `Release ${task.id}`;
      body = (
        <>
          <p>Its scope is released, and its changed files are reverted unless you keep them.</p>
          <Checkbox label="Keep changed files" checked={keepFiles} onChange={() => setKeepFiles((k) => !k)} />
        </>
      );
      footer = <Button intent="danger" text="Release" onClick={() => submit(() => workreg.release(task.id, keepFiles))} />;
      break;
    }
  }

  return (
    <Dialog isOpen title={title} onClose={close} className="work-dialog">
      <DialogBody>
        {body}
        {error && <p className="page-error">{error}</p>}
      </DialogBody>
      <DialogFooter actions={footer} />
    </Dialog>
  );
}
