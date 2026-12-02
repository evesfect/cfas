# Unity CLI reference

Verified 2026-12-01 against the game `abitphysical` (Unity 6000.7.0b10), Unity CLI 1.1.0, `com.unity.pipeline` 1.0.1, Windows 11. All commands are `unity command <group> <name> --project-path <game>`.

## Verdicts

| Need (§6.3) | Command | Verdict |
|---|---|---|
| Health | `editor status` | **Yes.** Answers in ~0.3 s, also mid-compile and mid-test. Fields used: `status`, `compiling`, `codeLoadCount` (increments on every domain reload), `autoRefresh`, `playMode`. |
| Dialogs | `editor status` | **Yes.** While a modal dialog is open, every `unity command` exits **18** (`AWAITING_INPUT`) within ~0.2 s and prints the dialog's level, title, message and buttons on stderr. `unity status --format json` gives `blockedBy: {reason: "dialog", dialogs: [{level, title}]}`. The CLI cannot answer a dialog. |
| Safe Mode | `unity status`, `unity pipeline editors` | **Workaround.** The startup prompt is reported (`STATUS_BLOCKED_BY_DIALOG_SAFE_MODE`). Once in Safe Mode the CLI does not label it: `safeMode` stays `null` and `unity status` exits 6 with `STATUS_PIPELINE_LOAD_PENDING` (Editor running, server unreachable). Treat a persisting "Editor running, server unreachable" as unreachable (§5.4). `Logs/Editor.log` in the project contains `Safe Mode:` if the hub wants to name the cause. |
| Unfocused operation | `editor set_auto_tick --enabled true` | **Yes.** Persists across domain reloads (SessionState), lost on Editor restart. Set it before every round. |
| Auto-refresh off | Editor preference `kAutoRefreshMode = 0` | **Yes.** Machine-wide EditorPrefs value; survives reloads and restarts (already off on this machine). Read it as `autoRefresh` in `editor status`. Set it in Preferences > Asset Pipeline > Auto Refresh, or with `script eval 'UnityEditor.EditorPrefs.SetInt("kAutoRefreshMode", 0);'`. |
| Compile | `script recompile` + `script recompile_status` | **Yes.** Picks up new and changed files with auto-refresh off. `recompile` calls `AssetDatabase.Refresh()`, so it also imports changed scenes, prefabs and assets. Read `failed` and `errors`; each error is `"Assets\\…\\File.cs(line,col): error CSxxxx: message"`, all files listed. `compilationFailed` can lag a few seconds after a fixed compile. A repeat `recompile` with errors still standing exits 6 with `{"status":"failed"}`. |
| Tests | `test list`, `test run`, `test status`, `test cancel` | **Yes, one gap.** Per-test failures are not opaque: `test run` (EditMode) and `test status --detail failures` return `{fullName, status, duration, message, stackTrace}` with `file:line`. PlayMode needs `--async-tests true` and polling `test status`. `--filter-type category --filter Isolated` works. **Gap:** `--filter` is one case-insensitive substring (`assembly`, `testname`) or one exact category; a list of exact test names cannot run in one run. |
| Setup scripts | `script run --file AgentScripts/... --entry Type.Method` | **Yes.** Sees types compiled in the last reload; saved a prefab and a new scene without touching the open scene; reruns idempotent. Fails with "untitled scene unsaved" if run straight after an EditMode test run, so run setup before tests (§5.6 order). Errors map to `file:line` in the script. |
| Play Mode | `editor.playmode start` / `stop` | **Yes.** Clean entry and exit; turns Run In Background on for the session. Unsaved scene changes stay dirty and in memory; nothing is written to disk. This project enters Play Mode without a domain reload. |
| Screenshots | `capture game_view --output-path <file>` | **Yes.** ~0.3 s, works in Play Mode while unfocused. No extension needed. |
| Concurrency | — | **Yes, one hazard.** Commands run strictly one at a time; read-only calls (`editor status`, `console status`, `test list`, `script eval`) answer during test runs and compiles. At the domain reload each caller gets one failed call (~1 s), and an `eval` arriving then waits until the reload ends (~16 s). **Hazard:** any new `test run` cancels the run in progress, so an agent's `test run` silently cancels a round's tests. |

## Timings

| Operation | Measured |
|---|---|
| Recompile, new assembly | 44 s |
| Recompile, changed file | 10–16 s |
| Recompile, compile error | 5–11 s |
| Recompile, nothing changed | 4 s |
| EditMode run (probe assembly, 3 tests) | 3.5–4.3 s |
| PlayMode run | ~4–7 s overhead + test time |
| `test cancel` during Play Mode | Editor stopped in < 0.3 s |
| `script run` setup script | 0.4–1 s (compile 30–60 ms) |
| Enter Play Mode until frames advance | 3–6 s |
| Editor restart with compile errors until Safe Mode prompt | 26 s |

## `unity-extensions`

One command: **run an exact list of test names in one run** (Test Framework `Filter.testNames`), with results persisted across the Play Mode domain reload and read back like `test status`. Needed for the test union in §5.6. Everything else is covered by Pipeline 1.0.1.
