---
description: Reject this session's tested task with what to fix (CFAS).
argument-hint: <what to fix>
disable-model-invocation: true
---

CFAS's UserPromptSubmit hook handles /reject before it reaches you, so you are reading this only because the CFAS hooks are not active in this session. Do not reject, fix or change anything. Tell the user that the CFAS hooks did not run (check `.claude/settings.json` and that `cfas` is on PATH), and that they can reject from a terminal with `workreg reject <task> --feedback "..." --as human:<name>`.
