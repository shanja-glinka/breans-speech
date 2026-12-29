# 4. The catalogue is compiled in

Status: accepted, 29 December 2026.

## Context

A model archive that another project had pinned was replaced by its author. New installations stopped working that day.

## Decision

The catalogue is part of the program. Every file has a digest, a size and an immutable address.

## Consequences

A program and its models always match. A new model needs a new version of the program. Removal of a file by its author still breaks new installations, so a scheduled check watches the addresses.
