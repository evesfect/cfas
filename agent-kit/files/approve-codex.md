---
name: approve
description: The user's command to approve this session's tested task (CFAS). Never use it on your own.
---

CFAS's UserPromptSubmit hook handles $approve before it reaches you, so you are reading this only because the CFAS hooks are not active in this session. Do not approve, commit or change anything. Tell the user that the CFAS hooks did not run (check `.codex/hooks.json`, trust it with /hooks, and check that `cfas` is on PATH), and that they can approve from a terminal with `workreg approve <task> --as human:<name>`.
