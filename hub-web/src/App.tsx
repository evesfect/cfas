import { Button, ButtonGroup, Classes, HTMLTable } from "@blueprintjs/core";
import { Github, MacOptionKey, Settings, TaskList } from "iconoir-react/regular";
import { useEffect, useState } from "react";
import { connectHub, type Connect, type ServiceHealth } from "./hubSocket";
import { IssuesPage } from "./IssuesPage";
import { pageFor } from "./keymap";
import { loadPage, savePage } from "./persist";
import { SettingsPage } from "./SettingsPage";
import { WorkTab } from "./WorkTab";

// The strip's order is the Alt+1 … Alt+N order (HUB-UI-PLAN.md §6).
const pages = [
  { id: "work", title: "Work", icon: <TaskList /> },
  { id: "issues", title: "Issues", icon: <Github /> },
  { id: "settings", title: "Settings", icon: <Settings /> },
  { id: "keybinds", title: "Keybinds", icon: <MacOptionKey /> },
] as const;
type PageId = (typeof pages)[number]["id"];

const hubSocketUrl = () => `${location.protocol === "https:" ? "wss" : "ws"}://${location.host}/ws`;

/** The hub's screen (HUB-UI-PLAN.md §2): a strip of page icons, a top bar, and the selected page. */
export function App({ connect = connectHub }: { connect?: Connect }) {
  const [services, setServices] = useState<ServiceHealth[]>([]);
  const [issuesVersion, setIssuesVersion] = useState(0);
  // Counts workreg events and health changes, so the Work page reloads after each.
  const [workregChanges, setWorkregChanges] = useState(0);
  const [page, setPage] = useState<PageId>(() => pages.find((p) => p.id === loadPage(localStorage))?.id ?? "work");

  useEffect(() => savePage(localStorage, page), [page]);

  useEffect(() => {
    const hub = connect(hubSocketUrl(), {
      onMessage: (m) => {
        switch (m.type) {
          case "health":
            setServices(m.services);
            setWorkregChanges((n) => n + 1);
            break;
          case "event":
            if (m.service === "workreg") setWorkregChanges((n) => n + 1);
            break;
          case "issues":
            setIssuesVersion((v) => v + 1);
            break;
        }
      },
      // Without the hub, no service's health is known.
      onDisconnect: () => setServices((s) => s.map((h) => ({ ...h, reachable: false, error: "hub disconnected" }))),
    });
    return () => hub.stop();
  }, [connect]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const i = pageFor(e, pages.length);
      if (i === undefined) return;
      e.preventDefault();
      setPage(pages[i].id);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const current = pages.find((p) => p.id === page)!;
  return (
    <div className="hub">
      <nav className="page-strip" aria-label="Pages">
        <ButtonGroup vertical variant="minimal">
          {pages.map((p, i) => (
            <Button
              key={p.id}
              icon={p.icon}
              aria-label={p.title}
              title={`${p.title} (Alt+${i + 1})`}
              active={page === p.id}
              aria-pressed={page === p.id}
              onClick={() => setPage(p.id)}
            />
          ))}
        </ButtonGroup>
      </nav>
      <header className="topbar">
        <h1 className="page-title">{current.title}</h1>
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
        </div>
      </header>
      <main className="page">
        {page === "work" && <WorkTab changes={workregChanges} />}
        {page === "issues" && <IssuesPage issuesVersion={issuesVersion} />}
        {page === "settings" && <SettingsPage />}
        {page === "keybinds" && <KeybindsPage />}
      </main>
    </div>
  );
}

function KeybindsPage() {
  return (
    <HTMLTable compact className="keybinds">
      <tbody>
        {pages.map((p, i) => (
          <tr key={p.id}>
            <td>
              <span className={Classes.KEY_COMBO}>
                <kbd className={Classes.KEY}>Alt</kbd>
                <kbd className={Classes.KEY}>{i + 1}</kbd>
              </span>
            </td>
            <td>Open {p.title}</td>
          </tr>
        ))}
      </tbody>
    </HTMLTable>
  );
}
