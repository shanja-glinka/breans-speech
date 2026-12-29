# 8. MIT core, GPL worker

Status: accepted, 29 December 2026.

## Context

TinyASR and its models are GPL-3.0-or-later. The program should be easy to embed.

## Decision

Everything except the TinyASR worker is MIT. The worker is a separate program with its source in this repository.

## Consequences

Code never moves from the worker into the core. The split has not been reviewed by a lawyer; that review comes before the first public release.
