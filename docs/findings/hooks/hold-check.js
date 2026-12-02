// PreToolUse hook for Claude Code and Codex: refuses file writes to paths under a workreg write-hold.
// Runs `workreg hold-check <path>` for each written path. Exit 2 means held (stdout is the reason);
// anything else, including workreg being absent, allows the write.
const { spawnSync } = require('child_process');

function writtenPaths(toolName, input) {
  if (input.file_path) return [input.file_path];         // Claude Write, Edit, MultiEdit
  if (input.notebook_path) return [input.notebook_path]; // Claude NotebookEdit
  if (toolName === 'apply_patch' && typeof input.command === 'string') {
    return [...input.command.matchAll(/^\*\*\* (?:Add File|Update File|Delete File|Move to): (.+)$/gm)].map(m => m[1].trim());
  }
  return [];
}

function holdCheck(path, cwd) {
  const workreg = process.env.WORKREG || 'workreg';
  // No shell: paths come from the model and must not be interpreted. A .js WORKREG is a test stub.
  return workreg.endsWith('.js')
    ? spawnSync(process.execPath, [workreg, 'hold-check', path], { cwd, encoding: 'utf8' })
    : spawnSync(workreg, ['hold-check', path], { cwd, encoding: 'utf8' });
}

let raw = '';
process.stdin.on('data', d => raw += d).on('end', () => {
  const payload = JSON.parse(raw);
  for (const path of writtenPaths(payload.tool_name, payload.tool_input || {})) {
    const r = holdCheck(path, payload.cwd);
    if (r.status === 2) {
      process.stdout.write(JSON.stringify({ hookSpecificOutput: { hookEventName: 'PreToolUse', permissionDecision: 'deny',
        permissionDecisionReason: `${path} is write-held: ${r.stdout.trim()}. Do not write there until the hold is lifted; work elsewhere or wait.` } }));
      return;
    }
  }
});
