import { Button, FormGroup, HTMLSelect, InputGroup } from "@blueprintjs/core";
import { NavArrowDown } from "iconoir-react/regular";
import { useEffect, useState } from "react";
import { getSettings, updateSettings, type Settings } from "./api";
import { useAction } from "./useAction";

/** The hub's settings, shared by everyone using the hub. */
export function SettingsPage() {
  const { error, run } = useAction();
  const [settings, setSettings] = useState<Settings>();
  const [saved, setSaved] = useState(false);
  useEffect(() => run(() => getSettings().then(setSettings)), []); // eslint-disable-line react-hooks/exhaustive-deps
  if (!settings) return error ? <p className="page-error">{error}</p> : null;

  return (
    <form
      className="settings-section"
      onSubmit={(e) => {
        e.preventDefault();
        // An owner not yet set stays unset; the hub accepts only a human:<name> ID.
        run(() => updateSettings(settings.owner ? { owner: settings.owner } : {}).then((s) => (setSettings(s), setSaved(true))));
      }}
    >
      <SectionLabel title="Hub" note="shared by everyone using this hub" />
      <FormGroup inline label="Owner" labelFor="owner" helperText="The hub acts in workreg as this human:<name> ID.">
        <InputGroup
          id="owner"
          size="small"
          value={settings.owner}
          placeholder="human:<name>"
          onChange={(e) => (setSaved(false), setSettings({ ...settings, owner: e.target.value }))}
        />
      </FormGroup>
      <div className="settings-actions">
        <Button size="small" type="submit" intent="primary" text="Save" />
        {saved && <span className="hint">Saved.</span>}
      </div>
      {error && <p className="page-error">{error}</p>}
    </form>
  );
}

function SectionLabel({ title, note }: { title: string; note: string }) {
  return (
    <div className="page-header">
      <p className="section-label">
        {title} <span className="section-note">· {note}</span>
      </p>
    </div>
  );
}

/** Blueprint's select with an iconoir caret. */
export function Select({ id, value, options, onChange }: { id: string; value: string; options: { label: string; value: string }[]; onChange: (v: string) => void }) {
  return (
    <div className="hub-select">
      <HTMLSelect id={id} fill value={value} options={options} onChange={(e) => onChange(e.currentTarget.value)} />
      <NavArrowDown width={14} height={14} />
    </div>
  );
}
