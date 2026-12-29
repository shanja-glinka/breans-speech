# Rules for coding agents

Read [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) first. It is the design, and code follows it. If a change needs a different design, change that document in the same commit and say why.

## Map

| Path | What it holds |
|---|---|
| `cmd/breans-speech` | Composition root. No logic |
| `internal/domain` | Rules without I/O |
| `internal/app` | Use cases |
| `internal/ports` | Small interfaces, declared for their consumers |
| `internal/adapters` | CLI, MCP, HTTP, worker supervisor, pack store, decoder, settings |
| `client` | Public Go client |
| `contract` | Worker protocol and HTTP API. Written before the code |
| `catalogue` | Models and engines as data |
| `engines` | Rust workers. `engines/tinyasr` is GPL-3.0-or-later, the rest is MIT |

## Rules

1. Dependencies point inwards: `domain ← app ← ports ← adapters ← cmd`.
2. A limit is a named domain value with a source. No duration, size or memory number lives in an adapter.
3. Nothing is cut silently. A partial result says how much was processed.
4. Audio, recognised text and vocabulary never reach a log.
5. A new abstraction needs a second real user.
6. An error has a code from the closed list, a message and an action.
7. Every package has `doc.go`: what it owns, what it does not, its invariants, its tests. Every exported symbol has a full sentence.
8. Comments explain why.
9. Code from `engines/tinyasr` is never copied or linked into the MIT parts. They talk only through the worker protocol.
10. Files under `engines/tinyasr/vendor` are upstream sources. Do not edit them.

## Checks

```sh
go vet ./... && go test -race ./...
cargo test --manifest-path engines/Cargo.toml
```
