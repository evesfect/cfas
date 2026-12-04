---
description: Approve this session's tested task and commit it (CFAS).
disable-model-invocation: true
---

CFAS's UserPromptSubmit hook handles /approve before it reaches you, so you are reading this only because the CFAS hooks are not active in this session. Do not approve, commit or change anything. Tell the user that the CFAS hooks did not run (check `.claude/settings.json` and that `cfas` is on PATH), and that they can approve from a terminal with `workreg approve <task> --as human:<name>`.
