# 2. A process boundary instead of bindings

Status: accepted, 29 December 2026.

## Context

During measurements one engine grew to 9.3 GB while processing a long recording. Native code can also crash.

## Decision

An engine never runs inside the core. They talk over pipes through a small protocol.

## Consequences

Stopping a worker returns all its memory. A crash is one failed job. Each engine keeps its own licence. Starting a worker costs a fraction of a second, so it stays loaded for a few minutes.
