# 6. A long recording is processed in part and marked

Status: accepted, 29 December 2026.

## Context

A hidden limit of a few seconds looks like a bad recogniser. A refusal helps nobody.

## Decision

A limit is a named rule. The part within it is processed, and the result says how much and which rule applied.

## Consequences

Every interface must show the mark. A caller can lower a limit and never raise it.
