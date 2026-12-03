import { Classes, HTMLTable, Tab, Tabs } from "@blueprintjs/core";
import { Github, List, MacOptionKey, Settings } from "iconoir-react/regular";
import { useState, type ReactNode } from "react";
import { IssuesPage, type IssuesPageProps } from "./IssuesPage";
import { keymap, mouseBindings } from "./keymap";
import { SessionsPage, type SessionsPageProps } from "./SessionsPage";
import { SettingsPage, type SettingsPageProps } from "./SettingsPage";

type Page = "sessions" | "issues" | "settings" | "keybinds";

const pageTab = (id: Page, label: string, icon: ReactNode, panel: React.JSX.Element) => (
  <Tab id={id} aria-label={label} title={<span title={label}>{icon}</span>} panel={panel} />
);

/** The sidebar: a strip of page icons beside the selected page (HUB-UI-PLAN.md §6). */
export function Sidebar(props: SessionsPageProps & IssuesPageProps & SettingsPageProps) {
  const [page, setPage] = useState<Page>("sessions");
  return (
    <aside className="sidebar">
      <Tabs id="sidebar-pages" vertical renderActiveTabPanelOnly selectedTabId={page} onChange={(id) => setPage(id as Page)}>
        {pageTab("sessions", "Sessions", <List />, <SessionsPage {...props} />)}
        {pageTab("issues", "Issues", <Github />, <IssuesPage {...props} />)}
        {pageTab("settings", "Settings", <Settings />, <SettingsPage {...props} />)}
        {pageTab("keybinds", "Keybinds", <MacOptionKey />, <KeybindsPage />)}
      </Tabs>
    </aside>
  );
}

function KeybindsPage() {
  return (
    <>
      <div className="page-header">
        <p className="section-label">Keybinds</p>
      </div>
      <HTMLTable compact className="keybinds">
        <tbody>
          {[...keymap, ...mouseBindings].map((k) => (
            <tr key={k.label}>
              <td>
                <span className={Classes.KEY_COMBO}>
                  {k.label.split("+").map((key) => (
                    <kbd key={key} className={Classes.KEY}>
                      {key}
                    </kbd>
                  ))}
                </span>
              </td>
              <td>{k.description}</td>
            </tr>
          ))}
        </tbody>
      </HTMLTable>
    </>
  );
}
