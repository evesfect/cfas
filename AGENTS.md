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