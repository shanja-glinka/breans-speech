# 1. Go for the core, native workers for engines

Status: accepted, 29 December 2026.

## Context

The program ships inside products that are built in Go without a C compiler for four platforms. The engines are written in Rust and C++.

## Decision

The core is a static Go program. Each engine is a separate native program.

## Consequences

The core cross-compiles from any machine. Engines need a native build for each platform, which CI does. Contributors meet two languages, but rarely in the same change.
