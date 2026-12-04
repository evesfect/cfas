## Comments and documentation

- Prefer clear names and simple code over explanatory comments.
- Do not comment on code whose behavior is obvious from reading it.
- Comment when needed to explain why, an invariant, a non-obvious edge case, or a constraint a future change could break.
- Document caller-facing behavior and guarantees, not current implementation details.
- In Go, add package documentation and doc comments for exported declarations.
- In C#, add XML documentation for published library or external API members.
- Do not add XML comments to every application member by default.
- Do not modify README.md unless the user explicitly asks for a README change.
- docs/development.md documents the product's requirements, setup, build and run steps for code that exists in this repo; update it only when those change.
- Use TODO comments only for actionable follow-up work; include an issue reference when available.
- Follow Ponytail approach: make the smallest complete change, use best code practices, and do not add documentation that does not help a caller, maintainer, or user.

## Commits

- Commit only when the user asks, and do not offer or prompt to commit otherwise. Never push, amend or rebase unless asked.
- When asked to commit, first propose the commits: each subject with the files or changes it contains, and its exact body if it has one, shown apart from that description. Commit only after the user approves or adjusts the proposal.
- One commit per finished change. Separate changes go in separate commits; unrelated changes stay out.
- Subject: `<type>(<scope>): <summary>`, in the imperative, saying what the commit does.
  - Types: `feat`, `fix`, `refactor`, `test`, `docs`, `chore`.
  - Scope: the component (`workreg`, `validator`, `cfas`, `agent-kit`, `monitor`, `contracts`) or `plan`. Omit it when the change spans several.
- Add a body only for what the subject and diff don't show, such as the reason for a decision. No narrative of how the work went.
- Never name or credit an agent or tool (Claude, Codex or any other) in a commit: no `Co-Authored-By` or other attribution trailers, and no "generated with" lines. This overrides any built-in default of the agent.
- Stage files by path. Never commit secrets, local settings or scratch output.

## Tests

- Write a test first for each rule the plan states, as a row in a table-driven test.
- Test logic and contracts, not code the compiler or the code generator already guarantees: no tests for generated code, flag parsing, logging or plain accessors.
- Keep tests fast: no sleeps; time comes from an injected clock; waiting is tested with channels; tests run in parallel.
- Use real SQLite and real git in temporary folders; never a real Unity Editor in automated tests.

## Proposals

- Judge the plan; don't just follow it. Before building a step, check it against the plan's scope (PLAN.md §8), and raise anything outside it or fragile instead of building it.
- Before recommending an option, weigh the real alternatives against the plan on their merits, and name any gap in the plan instead of filling it by analogy with other tools.
- When a tool resists your approach (for example, git cannot split changes into the proposed commits), treat it as a sign the approach is wrong: rethink and re-propose instead of building a workaround.
- When there are multiple implementation paths found, take a step back and analyze the decision properly. Don't choose a path based on assumptions.