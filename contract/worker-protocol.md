# Worker protocol, version 1

The service core starts a worker, talks to it over standard input and output, and may kill it at any moment. A worker serves one request at a time.

## Command line

```text
<worker> run --protocol 1 --asset NAME=PATH... [--threads N] [--device auto|cpu|metal|vulkan] [--memory-cap-mb N]
<worker> describe
```

- `describe` prints the `ready` message without `languages` and without loading a model, then exits with 0.
- `--asset` may be repeated. The catalogue entry defines the names, for example `model`, `vad`, `lid`.
- A worker opens only these files. It uses no network and starts no other program.
- An unknown option or asset is an error. The worker does not ignore it.

## Framing

Every message is one line of UTF-8 JSON that ends with `\n`. A line is at most 1 MiB. Raw audio follows a `transcribe` line and is not JSON. Standard error is for diagnostics: at most 64 KiB per process, never recognised text or vocabulary.

## Worker to core

| `type` | When | Fields |
|---|---|---|
| `ready` | Once, after the model is loaded | `protocol`, `engine {name, version}`, `languages[]`, `capabilities[]`, `max_seconds`, `settings[]` |
| `language` | Before the first segment, if the language was detected | `id`, `language`, `confidence` 0 to 1 |
| `segment` | For each finished piece, in order | `id`, `start`, `end` in seconds, `text` |
| `progress` | At least every 2 seconds of work | `id`, `processed_seconds` |
| `done` | Last message of a successful request | `id`, `language`, `speech` true or false |
| `error` | Last message of a failed request, or instead of `ready` | `id` if known, `code`, `message` |

Capabilities in version 1: `language_detection`, `punctuation`, `timestamps`, `vocabulary`, `identify`. Speech detection is mandatory and is not listed: a worker answers `speech: false` with no segments when it hears no speech.

`max_seconds` is the longest audio of one request. The core splits longer recordings at quiet places.

`settings` names the engine-specific settings the worker accepts.

## Core to worker

```json
{"type":"transcribe","id":"7","samples":233824,"languages":["ru","en"],"vocabulary":["Playwright"],"settings":{"beam":4}}
```

- Exactly `samples` values follow: signed 16-bit little-endian, mono, 16 kHz.
- `languages` holds the allowed languages, the most likely first. One entry fixes the language. An empty list means every language of the model.
- `vocabulary` may be empty: at most 200 phrases of at most 80 characters. A worker without the capability receives an empty list.
- A worker with the capability `identify` also accepts `{"type":"identify","id":"8","samples":480000,"languages":[]}` followed by audio. It answers with `language` and `done`, without segments. An empty list means every language the detector knows. Such a worker may be started without the asset `model`; then it accepts only `identify`, and `languages` in `ready` lists what the detector knows.
- Closing standard input ends the worker with exit code 0. There is no cancel message: the core kills the process.

## Error codes of a worker

| Code | Meaning | Worker continues |
|---|---|---|
| `model_invalid` | A file is missing, damaged or of another version | no |
| `request_invalid` | The request breaks this contract | yes, if the audio could be skipped |
| `language_unsupported` | No allowed language is in the model | yes |
| `memory_limit` | The process went above `--memory-cap-mb` | no, exit code 99 |
| `engine_failed` | The engine reported a failure | no |

## Memory

A worker measures its own private memory at least every 50 ms from a separate thread. Above the cap it prints `memory_limit` and exits with 99, even in the middle of a computation. Pages of a mapped model file do not count. The core watches the process from outside as a second guard.

## Exit codes

`0` normal end, `1` failure described by the last `error`, `2` wrong command line, `99` memory cap.

## Conformance

`engines/conformance` runs every worker against this text: description, loading, silence, noise, speech, two requests in a row, a fixed and a detected language, a too long request, a damaged model, closed input, the memory cap.
