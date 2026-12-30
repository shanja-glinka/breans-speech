# breans-speech architecture

Updated 30 December 2026 for private servers.

breans-speech turns speech into text on the machine where it runs. People use it from a terminal, agents use it through MCP, programs use it through a local API. It also ships inside other products, which embed it as a separate program.

## 1. Scope

**In scope now:** transcription of recordings, choice of a model, installation of models, limits, a job queue.

**Planned as separate operations:** speech synthesis, live transcription, speaker separation. The design leaves a place for them (section 11) and contains no code for them.

**Out of scope:** storing conversations, user accounts, access rights between people, network services for the public internet. The host product owns those.

## 2. Goals, in order

| Goal | How it is checked |
|---|---|
| The words are right | WER budget per model and language in CI (section 13) |
| The machine stays usable | A memory cap per worker, bounded buffers in the core. A five-minute recording is part of every release test |
| Nothing is lost silently | Every partial result says how much was processed |
| An agent succeeds on the first call | One tool, working defaults, errors that name the next step |
| A new model needs no code | A catalogue entry and its measurements are enough |
| Audio stays on the machine | The only outgoing requests download pinned files |

The memory goal comes from a measurement. On 29 December 2026 one recognition process that ran without limits grew to 9.3 GB.

## 3. Shape of the system

```mermaid
flowchart LR
  person[Person] --> cli[CLI]
  agent[Agent] --> mcp[MCP]
  app[Host product or other app] --> api[Local HTTP API]
  cli --> core
  mcp --> core
  api --> core
  core[Service core, Go] --> store[(Pack store)]
  core --> sup[Supervisor]
  sup --> w1[Worker: tinyasr]
  sup --> w2[Worker: transcribe.cpp]
```

There are two kinds of process:

- **Service core.** One static Go program. It owns the queue, the settings, the choice of a model and all interfaces. It never loads a neural network.
- **Engine worker.** A small native program around one engine. It loads one model and transcribes. The core starts it, watches its memory and can kill it at any moment.

This boundary does four jobs at once: a native crash cannot take the service down, stopping a worker returns all its memory, each engine keeps its own licence, and a new engine does not touch the core.

An **instance** is a home directory with its own socket, settings and lock, so one copy runs per home. A standalone installation has one instance per OS user: the first client starts it, and it exits after a quiet period. A host product runs its own instance, starts and stops it, and replaces it together with its own release. Instances may share the pack store, because packs are addressed by digest.

A worker unloads after a short idle time in both cases.

## 4. Code structure

Dependencies point inwards: `domain ← app ← ports ← adapters ← cmd`. A linter enforces the rule.

```text
cmd/breans-speech/        composition root: wires everything, holds no logic
internal/domain/          recording, transcript, job, limit, plan, error codes. No I/O
internal/app/             use cases: transcribe, installpack, status
internal/ports/           small interfaces declared for the use cases
internal/adapters/
  cli/ mcp/ httpapi/      ways in
  worker/                 supervisor and worker protocol
  packstore/              download, verification, disk quota
  decoder/                WAV natively, other formats through ffmpeg
  settings/               layered configuration
client/                   public Go client, semantic versioning
contract/                 OpenAPI and worker protocol schemas, the source for docs and tests
catalogue/                models and engines as data
engines/sdk/              shared Rust code of the workers
engines/tinyasr/          GPL-3.0-or-later
engines/transcribe-cpp/   MIT
eval/                     accuracy and memory harness
docs/
```

| Component | Owns | Must not |
|---|---|---|
| `domain` | Rules that hold for every interface | Read files, clocks or the environment |
| `app` | Order of steps and transactions of one use case | Know about HTTP, MCP or an engine |
| `worker` | Processes, deadlines, memory | Choose a model |
| `packstore` | Files on disk and their digests | Decide what to install |
| Interfaces | Parsing and presentation | Hold a rule another interface would need |

## 5. Vocabulary

| Term | Meaning |
|---|---|
| Recording | Input audio with its real duration |
| Job | One accepted request and its state |
| Transcript | Text, segments, language and how much of the recording it covers |
| Engine | Software that runs models, for example transcribe.cpp |
| Model | Trained weights with languages and capabilities |
| Variant | One quantisation of a model |
| Pack | A versioned, verified bundle on disk: an engine, a variant or a decoder |
| Plan | The chosen model, variant and device, with the reasons |
| Policy | What this deployment allows |
| Profile | A named set of preferences and limits for one use |

## 6. Life of a job

```text
queued → preparing → running → succeeded
   │         │          │
   └─────────┴──────────┴────→ failed(code) | cancelled
```

`preparing` means that a pack is being installed. Final states never change.

A recording passes through these stages, each a separate function with its own tests:

1. **Decode** to 16 kHz mono as a stream, in bounded buffers. Decoder time, memory and output are limited too.
2. **Limit** the duration while decoding (section 9). Samples beyond the limit are never produced.
3. **Normalise** loudness, block by block. Decoded audio lives in a private temporary file, not in memory.
4. **Detect speech.** No speech gives an empty transcript with the reason `no_speech`. Detection only answers yes or no and never cuts words out. In our test, cutting silence before recognition lost whole phrases: 10 of 97 noisy recordings came back empty.
5. **Plan**: choose the model (section 8). If the caller named no language, a small detector listens to the first 30 seconds before the plan is made.
6. **Segment** long audio at quiet places, within the window the engine declares.
7. **Recognise** in a worker.
8. **Assemble** segments and record coverage.

**Queue.** It is bounded and has three classes: `interactive` (dictation), `message`, `batch` (long files). One worker job runs at a time by default. On a private server, set `workers` to allocate independent supervisors. The first free slot takes the highest-priority waiting job, FIFO among equals. Sharing the queue avoids stranding short jobs behind a busy worker. Each slot stays reserved from decode through result publication. The memory cap applies per worker, so operators also limit the whole service. Clients can connect to a private socket over an authenticated tunnel. With `serve --inference-only`, only status, transcription and individual job operations are available. The host owns authentication and transport. All clients on one instance belong to a single trust domain. When the queue is full, the caller gets `queue_full` at once.

**Repeated requests.** The key is the digest of the audio and of the options that change the result. A second identical request joins the running job. Cancelling removes one subscriber, and the work stops when the last one leaves.

**Results.** A finished result stays available until the caller confirms receipt, or for 15 minutes. It survives a restart of the core within that time. The core does not exit or update while an unconfirmed result is waiting. After that the text is deleted, because the host owns the data. A standalone user can turn on a cache.

**Memory cap.** On Linux the operating system enforces it where control groups are available. Elsewhere the core samples the worker's memory many times a second and kills it above the cap, so a short overshoot is possible.

**Failure.** If a worker exceeds its memory cap, it is killed. The job may continue once with a lighter allowed plan, and the transcript names both. A second failure ends the job.

## 7. Worker protocol

The core talks to a worker over standard input and output, one job at a time.

1. The worker prints a handshake: protocol version, engine version, capabilities, longest window.
2. The core sends a JSON header with options, then raw PCM.
3. The worker prints JSON lines: `segment`, `progress`, then `done` or `error`.

Rules:

- The core refuses an unknown major protocol version.
- A worker reads only the files named in its command line and opens no network connection.
- Diagnostics go to standard error, are bounded, and never contain recognised text.
- Every worker passes the same conformance suite: silence, noise, cancellation, a corrupt model, a five-minute recording, an early closed pipe.

## 8. Models and settings

### Catalogue

A model is data. The catalogue is compiled into the core, so the program and its pins always match.

```json
{
  "id": "gigaam-v4-ru-en",
  "engine": "transcribe-cpp",
  "languages": ["ru", "en"],
  "license": "MIT",
  "capabilities": ["punctuation", "timestamps"],
  "variants": [{
    "id": "q8",
    "files": [{
      "url": "https://…/resolve/<commit>/gigaam-v4-e2e-rnnt-Q8_0.gguf",
      "sha256": "debd6179b9948beba5c60c0944285e577f732610dd50dee1233884e4b46e3e29",
      "bytes": 255076352
    }],
    "memory_mb": 505
  }],
  "settings": {
    "threads": {"type": "integer", "min": 1, "max": 16, "default": "auto"}
  },
  "evidence": "eval/results/gigaam-v4-ru-en.json"
}
```

Engines have entries of the same kind. An engine pack names its target platform, engine revision, supported model formats, protocol version, digest, size, licence, and the source revision with build instructions. The digest is checked at installation and again before the worker starts.

**Pinning rules.** A URL must name an immutable revision, never a branch or a replaceable release asset. The digest and size are mandatory. A scheduled check downloads the headers of every file and reports a change. The reason is a real incident: an upstream archive was replaced on 25 December 2026, and installations that pinned the old digest stopped working.

### Concurrent pack operations

Each install holds a file lock for its variant until it publishes the ready marker. Removal counts an active install as a reference to all its objects, including those already verified. If removal runs first, the install can publish afterwards. Each object has its own lock, keyed by digest, for download, verification and extraction. An installer releases that lock before moving to the next object, so another variant can use shared files immediately.

The store lock protects lock file creation and cleanup, quota decisions, publication, removal and worker staging through the launch callback. Installers release it before waiting for an object or doing network and verification work. Each object lock records the temporary file and its expected length. Quota checks count the bytes on disk plus the reserved bytes still to come. After a crash the next store operation reclaims unlocked reservations and abandoned launch copies, keeping partial downloads for resumption.

### Choice of a model

`Plan(request, catalogue, installed, machine, policy)` is a pure function:

1. Drop what the policy forbids.
2. Drop models without the requested language or capability.
3. Drop variants that do not fit the memory cap.
4. Rank by the profile: measured accuracy for the language, or measured speed.
5. If the best model is not installed, use the best installed one and offer the better one.
6. If nothing suitable is installed, start with the smallest download, so the first result comes quickly. Then install the best model in the background.

Each request reads the published packs again. During a background download it can install the language detector and launch an installed model. Once the better model is ready, the next request can select it.

Vocabulary is a hint. A model that cannot use it stays eligible, and the plan says that the hint was ignored.

The plan carries its reasons, so `status` can answer "why this model".

Starting set:

| Model | Languages | Download | Memory, five minutes | Use |
|---|---|---|---|---|
| GigaAM v4 Q8 | Russian, English | 255 MB | about 505 MB | Default on a computer |
| TinyASR | 75, in language packs | about 40 MB for the first pack | about 320 MB | Small machines, other languages, first use while a larger model downloads |

Memory was measured on an Apple M4 Pro and includes the model file.

A small server was measured too: two cores of a 2014 Xeon (AVX2, no VNNI), lowest priority, memory cap 500 MB. TinyASR took 3 seconds for 15 seconds of speech and 29 to 41 seconds for 208 seconds. Its peak memory was 130 MB.

### Settings

Values come from five layers. A later layer wins, within the policy:

`built-in defaults → catalogue entry → settings file → environment → request`

```toml
profile = "accurate"            # accurate | fast | small
language = "auto"               # or a list: ["ru", "en"]
idle_unload = "5m"
memory_cap_mb = 1024
vocabulary = ["Playwright", "Postgres"]

[model."gigaam-v4-ru-en"]
variant = "q8"
device = "auto"                 # auto | cpu | metal | vulkan
```

- Each setting has a type, a range, a default and one line of help in one place. The CLI, the API and the reference page are generated from it.
- `breans-speech settings explain` prints each effective value and the layer it came from.
- An engine-specific setting is accepted only if the engine declared it in its handshake. An unknown setting is an error, not a silent no-op.

### Better results without a new model

| Improvement | Evidence |
|---|---|
| Vocabulary hints: names, projects, terms | In a small synthetic test with TinyASR, hints fixed three of the misheard terms and left others wrong |
| Speech detection before recognition | GigaAM wrote "Okay." on silence and noise. TinyASR did not |
| Loudness normalisation | Cut errors on quiet recordings in our test |
| Language hint from the caller | Prevents confusion between close languages, seen with Russian and Ukrainian |
| Retry of doubtful segments with a stronger model | Not measured. Needs a confidence signal first |

## 9. Limits

A limit is a named domain rule, never a number inside an adapter.

```go
// DurationLimit bounds how much of one recording a job may process.
type DurationLimit struct {
    Max    time.Duration
    Source LimitSource // which profile or policy set it
}

// Apply returns the part to process and whether something was left out.
func (l DurationLimit) Apply(total time.Duration) (process time.Duration, truncated bool)
```

| Profile | Longest recording | Class |
|---|---|---|
| `voice_message` | 3 minutes | `message` |
| `dictation` | 5 minutes | `interactive` |
| `recording` | 4 hours | `batch` |

- The effective limit is the smallest of the profile, policy and request limits. A request can only lower it.
- The profile is chosen by the trusted caller. A host product derives it from what it stores about the recording and never takes it from a model's arguments.
- The limit counts decoded samples. A duration written in a file header is only a hint.
- A longer recording is not refused. The first part is transcribed, and the result says so: `truncated: true`, `processed_seconds: 180`, `limit_source: "voice_message"`. `duration_seconds` is present only when it is known without decoding the rest.
- `status` publishes the effective limits, so an interface can warn before the work starts.
- The same type covers memory, queue length and disk quota.

A **policy** describes a deployment: allowed engines and models, memory cap, longest recording, whether packs may be downloaded. A server can allow only TinyASR and forbid downloads. The policy file belongs to the operator, and a request cannot override it.

## 10. Interfaces

All interfaces call the same use cases. The contract is written first, and a test fails if an operation exists in one interface and is missing from another without a stated reason.

### For agents: MCP

These tools serve a standalone installation, where the agent acts for the owner of the files. A host product exposes its own tool with its own access checks and does not pass file paths from a model.

| Tool | Purpose |
|---|---|
| `transcribe_audio` | Path in, text out. Optional: language, profile, vocabulary |
| `get_transcription` | Result of a long job, page by page |
| `speech_status` | Readiness, installed models, limits |

What makes the tools easy for an agent:

1. The call works with a path alone.
2. A short job returns text. A longer one returns a job id and tells when to ask again.
3. Text comes first, details go to structured content.
4. An incomplete result says so in its first line.
5. A transcript is marked as data from a recording, not as instructions.
6. Paths are limited to the folders the user allowed.

```json
{
  "code": "model_not_installed",
  "message": "No installed model supports German.",
  "action": "Run: breans-speech models install tinyasr --language de",
  "retryable": false
}
```

Error codes are a closed list in `domain`. Each has one documentation entry with the cause and the fix.

### For people: CLI

```sh
breans-speech transcribe note.ogg
breans-speech models list
breans-speech models install gigaam-v4-ru-en
breans-speech settings explain
breans-speech doctor
```

Every command supports `--json`. Exit codes are documented.

### For programs: local API and Go client

- A Unix socket with access for the current OS user is the default.
- TCP on the loopback address is optional and requires a token.
- `POST /v1/audio/transcriptions` accepts the common OpenAI request form, so existing tools can switch by changing the address. The supported subset is documented.
- `/v1/jobs` gives progress, cancellation and priorities.
- After an update the client compares versions. An older core finishes its jobs and restarts.

## 11. How to extend it

| Task | Steps | Core code |
|---|---|---|
| Add a model for an existing engine | Catalogue entry, run `eval`, commit the results | None |
| Add an engine | Worker on `engines/sdk`, conformance suite, licence notice, catalogue entry | None |
| Add a setting | Declaration with type, range and help | One declaration |
| Add an operation, for example `speak` | Contract, domain types, use case, port, interfaces, eval, documentation page | A new vertical slice. Existing operations stay unchanged |

An interface or an abstraction appears with its second real user, not before.

## 12. Patterns and why they are here

| Pattern | Problem it solves |
|---|---|
| Ports and adapters | The same rule must hold in the CLI, MCP and the API |
| Strategy with a data catalogue | Models change every few months, the core should not |
| Policy object | Limits must be visible, testable and impossible to bypass |
| Anti-corruption layer (the worker) | Native engines have their own types, crashes and licences |
| Supervisor and bulkhead | One bad job must not take the memory of the machine |
| State machine | Every client must see the same job states |
| Pipeline | Audio steps are tested and replaced one at a time |
| Single flight | Two people press the button, the work runs once |
| Contract first | Interfaces and documentation must not drift apart |

## 13. Quality gates

- Unit tests for the domain, the plan and the pipeline. Go race detector.
- The conformance suite for every worker on macOS and Linux, arm64 and amd64.
- `eval`: WER on fixed public recordings, including noise. A model whose errors grow beyond its budget does not ship.
- Memory: recordings of 15 seconds, 3 minutes and 5 minutes under the declared cap, and a very long compressed file that must stop at the limit.
- Installation from nothing, an interrupted download, a wrong digest, a full disk.
- Every command and example in the documentation runs in CI.

## 14. Security and privacy

- Audio and text are not logged. Logs carry job id, duration, model, time, memory and error code.
- Temporary files live in a private directory and are removed at the end of a job and at start-up.
- Packs are verified at installation, and worker executables again before each start. A changed file is never executed.
- There is no telemetry.

## 15. Documentation

All documentation is in English.

| Document | Reader and purpose |
|---|---|
| `README.md` | Anyone: what it is, first transcription in one minute |
| `docs/ARCHITECTURE.md` | Developer: this text |
| `docs/AGENTS-GUIDE.md` | Agent and its author: connecting MCP, the three tools, examples of good calls |
| `docs/API.md`, `docs/SETTINGS.md`, `docs/MODELS.md`, `docs/ERRORS.md` | Reference, generated from the contract, the settings, the catalogue and the error list |
| `docs/EXTENDING.md` | Developer: section 11 as step-by-step recipes |
| `docs/OPERATIONS.md` | Operator: policy, memory, updates, diagnosis |
| `docs/adr/` | Developer: one page per decision with context, choice and consequences |
| `AGENTS.md` | Coding agent that changes this repository: commands, rules, map |
| `CONTRIBUTING.md`, `SECURITY.md`, `CHANGELOG.md` | Contributors and users |

In code:

- Each package has `doc.go` with four points: what it owns, what it does not, its invariants, where its tests are.
- Each exported symbol has a full sentence that starts with its name.
- A comment explains why. The code shows what.
- Every measured number links to its result file.

## 16. Licences

The core, the client and the transcribe.cpp worker: MIT. The TinyASR worker and its model files: GPL-3.0-or-later, as their authors require. The corresponding source and build instructions are published with every release that contains them. Each pack contains its licence texts.

The intended split relies on separate processes that exchange only the worker protocol. A process boundary alone does not prove that the split is sufficient. A licence review is a condition for the first public release.

## 17. Decisions to record as ADRs

1. Go for the core, native workers for engines.
2. A process boundary instead of in-process bindings.
3. transcribe.cpp in place of sherpa-onnx for recognition.
4. The catalogue is compiled in and has no remote updates.
5. Speech detection never cuts audio.
6. Long recordings are cut to the limit and marked, not refused.
7. Results wait for confirmation before deletion.
8. Licence split.

## 18. Open questions

| Question | How it will be answered |
|---|---|
| Does GigaAM on transcribe.cpp accept vocabulary hints? | Handshake test. Until then the capability is off |
| Accuracy of the 21-language GigaAM | `eval` run. It is not in the starting set |
| Quality on real phone recordings | A small set recorded with consent |
| Worker packs for Linux arm64 and Intel Macs | Native CI builds. Only an Apple Silicon Mac has been measured |

## 19. Order of work

| Step | Result that ends it |
|---|---|
| 1. Skeleton: domain, contract, fake engine | The CLI and MCP pass their tests with a fake worker |
| 2. TinyASR worker and pack store | A clean machine transcribes a file. The memory test passes |
| 3. transcribe.cpp worker, catalogue, plan | `eval` reproduces the measured accuracy |
| 4. Documentation, licence review and first release | A person who has not seen the project succeeds with the README alone |
| 5. Embedding into the host products | Their own acceptance tests pass |
