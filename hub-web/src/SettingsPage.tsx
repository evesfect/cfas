import { Button, FileInput, FormGroup, HTMLSelect, InputGroup, NumericInput, SegmentedControl, Slider, TextArea } from "@blueprintjs/core";
import { NavArrowDown, Trash } from "iconoir-react/regular";
import { useEffect, useState, type Dispatch, type SetStateAction } from "react";
import { getSettings, listShells, updateSettings, type Settings, type ShellCommand } from "./api";
import {
  allSchemes,
  cursorStyles,
  fontSizes,
  lineHeights,
  parseSchemes,
  schemeOf,
  type Appearance,
  type CursorStyle,
} from "./appearance";
import { builtInSchemes, hubScheme } from "./schemes";
import { useAction } from "./useAction";

export interface SettingsPageProps {
  appearance: Appearance;
  setAppearance: Dispatch<SetStateAction<Appearance>>;
  hasBackground: boolean;
  /** Stores the background image in this browser, or removes it. */
  changeBackground: (image: Blob | undefined) => Promise<void>;
}

/** The hub's shared settings, then how this browser draws terminals. */
export function SettingsPage(props: SettingsPageProps) {
  return (
    <>
      <HubSettings />
      <TerminalSettings {...props} />
      <BackgroundSettings {...props} />
    </>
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

const commandKey = (c: string[]) => JSON.stringify(c);
const other = "other";

function HubSettings() {
  const { error, run } = useAction();
  const [settings, setSettings] = useState<Settings>();
  const [shells, setShells] = useState<ShellCommand[]>([]);
  const [otherShell, setOtherShell] = useState(false);
  const [saved, setSaved] = useState(false);
  useEffect(() => run(() => Promise.all([getSettings(), listShells()]).then(([s, sh]) => (setSettings(s), setShells(sh)))), []); // eslint-disable-line react-hooks/exhaustive-deps
  if (!settings) return error ? <p className="page-error">{error}</p> : null;

  const change = (u: Partial<Settings>) => {
    setSaved(false);
    setSettings({ ...settings, ...u });
  };
  const known = shells.some((sh) => commandKey(sh.command) === commandKey(settings.shell));
  const showOther = otherShell || !known;
  return (
    <form
      className="settings-section"
      onSubmit={(e) => {
        e.preventDefault();
        const { owner, scrollbackBytes, shell, githubProject } = settings;
        // An owner not yet set stays unset; the hub accepts only a human:<name> ID.
        run(() => updateSettings({ ...(owner && { owner }), scrollbackBytes, shell, githubProject }).then((s) => (setSettings(s), setSaved(true))));
      }}
    >
      <SectionLabel title="Hub" note="shared by everyone using this hub" />
      <FormGroup inline label="Owner" labelFor="owner" helperText="Shell sessions run as this human:<name> ID.">
        <InputGroup id="owner" size="small" value={settings.owner} placeholder="human:<name>" onChange={(e) => change({ owner: e.target.value })} />
      </FormGroup>
      <FormGroup inline label="Scrollback" labelFor="scrollback" helperText="Bytes kept per session for replay; applies to new sessions.">
        <NumericInput
          id="scrollback"
          size="small"
          fill
          buttonPosition="none"
          min={1}
          value={settings.scrollbackBytes}
          onValueChange={(n) => Number.isFinite(n) && change({ scrollbackBytes: n })}
        />
      </FormGroup>
      <FormGroup inline label="Default shell" labelFor="shell" helperText="Run by New › Default shell.">
        <Select
          id="shell"
          value={showOther ? other : commandKey(settings.shell)}
          options={[...shells.map((sh) => ({ label: sh.name, value: commandKey(sh.command) })), { label: "Other program…", value: other }]}
          onChange={(v) => {
            setOtherShell(v === other);
            if (v !== other) change({ shell: JSON.parse(v) });
          }}
        />
        {showOther && (
          <InputGroup
            size="small"
            aria-label="Shell program"
            placeholder="Path to the program"
            value={settings.shell[0] ?? ""}
            onChange={(e) => change({ shell: [e.target.value] })}
          />
        )}
      </FormGroup>
      <FormGroup inline label="GitHub Project" labelFor="github-project" helperText="Its Status follows each task; issues are read from the game repository's origin.">
        <InputGroup
          id="github-project"
          size="small"
          value={settings.githubProject}
          placeholder="https://github.com/users/<name>/projects/<n>"
          onChange={(e) => change({ githubProject: e.target.value })}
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

const capitalize = (s: string) => s[0].toUpperCase() + s.slice(1);

function TerminalSettings({ appearance, setAppearance }: SettingsPageProps) {
  const [json, setJson] = useState("");
  const [importError, setImportError] = useState<string>();
  const set = (u: Partial<Appearance>) => setAppearance((a) => ({ ...a, ...u }));
  const current = schemeOf(appearance);
  const isImported = appearance.imported.some((s) => s.name === current.name);

  const addSchemes = () => {
    try {
      const found = parseSchemes(json);
      const builtIn = found.find((s) => builtInSchemes.some((b) => b.name === s.name));
      if (builtIn) throw new Error(`${builtIn.name} is built in; rename the scheme to add it`);
      setAppearance((a) => ({
        ...a,
        imported: [...a.imported.filter((s) => !found.some((f) => f.name === s.name)), ...found],
        scheme: found[0].name,
      }));
      setJson("");
      setImportError(undefined);
    } catch (e) {
      setImportError((e as Error).message);
    }
  };

  return (
    <section className="settings-section">
      <SectionLabel title="Terminal" note="this browser" />
      <FormGroup inline label="Theme" labelFor="scheme">
        <Select
          id="scheme"
          value={current.name}
          options={allSchemes(appearance).map((s) => ({ label: s.name, value: s.name }))}
          onChange={(scheme) => set({ scheme })}
        />
        {isImported && (
          <Button
            variant="minimal"
            size="small"
            icon={<Trash />}
            text="Remove theme"
            onClick={() => set({ imported: appearance.imported.filter((s) => s.name !== current.name), scheme: hubScheme.name })}
          />
        )}
      </FormGroup>
      <FormGroup
        className="scheme-import"
        label="Add Windows Terminal schemes"
        labelFor="scheme-json"
        helperText="Paste one scheme, a list, or a settings.json. iTerm2-Color-Schemes has hundreds in its windowsterminal folder."
      >
        <TextArea id="scheme-json" fill size="small" value={json} onChange={(e) => setJson(e.target.value)} placeholder='{ "name": "…", "background": "#1e1e2e", … }' />
        <Button size="small" text="Add" disabled={!json.trim()} onClick={addSchemes} />
        {importError && <p className="page-error">{importError}</p>}
      </FormGroup>
      <FormGroup inline label="Font" labelFor="font" helperText="Any installed font; JetBrains Mono is built in.">
        <InputGroup id="font" size="small" value={appearance.fontFamily} onChange={(e) => set({ fontFamily: e.target.value })} />
      </FormGroup>
      <FormGroup inline label="Size" labelFor="font-size">
        <NumericInput
          id="font-size"
          size="small"
          fill
          buttonPosition="none"
          min={fontSizes.min}
          max={fontSizes.max}
          value={appearance.fontSize}
          onValueChange={(n) => n >= fontSizes.min && n <= fontSizes.max && set({ fontSize: n })}
        />
      </FormGroup>
      <FormGroup inline label="Line height" labelFor="line-height">
        <NumericInput
          id="line-height"
          size="small"
          fill
          buttonPosition="none"
          min={lineHeights.min}
          max={lineHeights.max}
          stepSize={0.1}
          minorStepSize={0.05}
          value={appearance.lineHeight}
          onValueChange={(n) => n >= lineHeights.min && n <= lineHeights.max && set({ lineHeight: n })}
        />
      </FormGroup>
      <FormGroup inline label="Cursor">
        <SegmentedControl
          size="small"
          options={cursorStyles.map((c) => ({ label: capitalize(c), value: c }))}
          value={appearance.cursorStyle}
          onValueChange={(c) => set({ cursorStyle: c as CursorStyle })}
        />
      </FormGroup>
      <FormGroup inline label="Opacity" helperText="Lower it to see the background image through terminals.">
        <Slider
          min={0}
          max={1}
          stepSize={0.05}
          labelStepSize={0.5}
          labelRenderer={(v) => `${Math.round(v * 100)}%`}
          value={appearance.opacity}
          onChange={(opacity) => set({ opacity })}
        />
      </FormGroup>
    </section>
  );
}

function BackgroundSettings({ hasBackground, changeBackground }: SettingsPageProps) {
  const { error, run } = useAction();
  return (
    <section className="settings-section">
      <SectionLabel title="Background" note="this browser" />
      <FormGroup inline label="Image" helperText="Shown behind the windows.">
        <FileInput
          fill
          small
          text={hasBackground ? "Change image…" : "Choose image…"}
          inputProps={{ accept: "image/*" }}
          onInputChange={(e) => {
            const image = e.currentTarget.files?.[0];
            if (image) run(() => changeBackground(image));
          }}
        />
        {hasBackground && <Button variant="minimal" size="small" icon={<Trash />} text="Remove image" onClick={() => run(() => changeBackground(undefined))} />}
      </FormGroup>
      {error && <p className="page-error">{error}</p>}
    </section>
  );
}
