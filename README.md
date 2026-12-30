# breans-speech

Speech to text on your own machine, for people, agents and programs. Audio stays local by default. You can also run a private recognition server.

> **Status: early.** Engines are published for macOS and Linux, both Intel and ARM. The program itself installs with Go:
>
> ```sh
> go install github.com/shanja-glinka/breans-speech/cmd/breans-speech@latest
> ```

## Start

```sh
breans-speech transcribe note.wav
```

The first run downloads a small model, so you get text in seconds. A larger and more accurate one follows in the background.

Formats other than WAV need [ffmpeg](https://ffmpeg.org) on the computer.

## Share a private server

After installing your models, start a persistent instance with three independent workers:

```sh
BREANS_SPEECH_WORKERS=3 breans-speech serve --idle-exit 0 --inference-only
```

Connect through the private Unix socket. See [server setup](docs/OPERATIONS.md) for sizing, a restricted SSH tunnel and automatic recovery.

## Give it to an agent

```sh
claude mcp add speech -- breans-speech mcp --allow-dir ~/Recordings
```

The agent gets three tools: transcribe a recording, read a long result page by page, and check what is installed. See the [guide for agents](docs/AGENTS-GUIDE.md).

## Use it from a program

The service listens on a Unix socket and accepts the common OpenAI request:

```sh
curl --unix-socket "$HOME/Library/Application Support/breans-speech/service.sock" \
  http://localhost/v1/audio/transcriptions -F file=@note.wav
```

On Linux the socket is in `~/.local/share/breans-speech`. Go programs can import `github.com/shanja-glinka/breans-speech/client`. See the [API](docs/API.md).

## What to expect

| | Russian, read | English, read | Russian in noise | Podcast | Download |
|---|---|---|---|---|---|
| GigaAM v4 | 2.7 | 5.2 | 3.9 | 5.9 | 256 MB |
| TinyASR | 5.2 | 7.4 | 8.8 | 8.3 | 39 MB |

Wrong words per hundred, lower is better. TinyASR also knows 73 more languages. How we measure: [eval](eval/README.md).

- **It chooses for you.** The language is detected, and the best model for it and for the machine is used. `--json` shows why.
- **It stays small.** Recognition runs in a separate process with a memory limit and unloads when idle.
- **It does not hide gaps.** When only a part was processed, the result says how much.

## More

[Settings](docs/SETTINGS.md) · [Models](docs/MODELS.md) · [Errors](docs/ERRORS.md) · [Running it on a server](docs/OPERATIONS.md) · [Architecture](docs/ARCHITECTURE.md) · [Adding a model or an engine](docs/EXTENDING.md)

## Build from source

```sh
go build -o bin/breans-speech ./cmd/breans-speech
engines/pack.sh native        # the engines; needs Rust and CMake
```

## Licences

The program is MIT, see [LICENSE](LICENSE). Everything under [engines/tinyasr](engines/tinyasr) and the TinyASR models are GPL-3.0-or-later, because they come from [tinyasr](https://github.com/dkaraush/tinyasr). They run as a separate program. GigaAM and transcribe.cpp are MIT.
