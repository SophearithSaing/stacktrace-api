# Working Principles

- Prefer simple, explicit implementations.
- Introduce abstractions for concrete needs, not hypothetical ones.
- Organize code by responsibility and keep dependencies focused.
- Keep public APIs small and naming consistent.
- Favor readable code over cleverness or compression.
- In multiline function and method calls, put each argument on its own line and the closing parenthesis on a separate line.
- Make meaningful tradeoffs explicit; avoid surprising behavior.
- Keep operational actions deliberate and separate.
- Test behavior at the appropriate layer without unnecessary duplication.
- Keep comments and documentation concise and purposeful.
- Add concise GoDoc comments to every function and method, including unexported ones and tests.
- Follow existing patterns and stay within the requested scope.

## Go feature layout

- Keep the model, repository, service, and handler in the same feature package. For HTTP features, preserve the call direction: handler → service → repository.
- Put shared feature models and payload types in `model.go`, SQL and persistence in `repository.go`, business validation and orchestration in `service.go`, and HTTP decoding, status mapping, and responses in `handler.go`. Register routes in `route.go`. Keep private helper types beside the responsibility that uses them.
- Extend the existing files first. If a layer needs to be split, use a role-specific file such as `rule_repository.go` or `rule_handler.go`. A feature that spans multiple layers belongs in multiple files.
- Follow `internal/agent` as the reference for adding an HTTP feature.
