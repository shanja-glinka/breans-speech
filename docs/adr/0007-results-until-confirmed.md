# 7. Results wait for confirmation

Status: accepted, 29 December 2026.

## Context

A caller can disappear between the end of the work and the delivery. The service must not become an archive of private text.

## Decision

A finished result stays on the disk until the caller confirms it, at most 15 minutes, also across a restart.

## Consequences

Every client confirms after saving. A lost caller loses the text after 15 minutes.
