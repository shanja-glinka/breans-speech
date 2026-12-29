# 5. Speech detection never cuts audio

Status: accepted, 29 December 2026.

## Context

Cutting silence before recognition lost whole phrases: 10 of 97 noisy recordings came back empty. Without detection GigaAM wrote "Okay." for silence.

## Decision

A detector only answers whether there is speech. The recogniser hears the whole recording.

## Consequences

Both problems are gone in our measurements. Long pauses cost some computing time.
