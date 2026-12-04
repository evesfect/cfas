---
name: reject
description: The user's command to reject this session's tested task with what to fix (CFAS). Never use it on your own.
---

CFAS's UserPromptSubmit hook handles $reject before it reaches you, so you are reading this only because the CFAS hooks are not active in this session. Do not reject, fix or change anything. Tell the user that the CFAS hooks did not run (check `.codex/hooks.json`, trust it with /hooks, and check that `cfas` is on PATH), and that they can reject from a terminal with `workreg reject <task> --feedback "..." --as human:<name>`.
