# breans-speech

Speech to text on your own machine, for people, agents and programs. Audio never leaves the computer.

> **Status: under construction.** There is no release yet. The design is in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

What it will give you:

- **A command:** `breans-speech transcribe note.ogg`
- **Tools for agents** through MCP, with working defaults and errors that name the next step
- **A local API** that accepts the common OpenAI transcription request

It chooses a model for the language and the machine, keeps memory under a cap, and always says when a result is incomplete.

## Licences

The core is MIT, see [LICENSE](LICENSE). Everything under [engines/tinyasr](engines/tinyasr) is GPL-3.0-or-later, because it contains [tinyasr](https://github.com/dkaraush/tinyasr). It is built as a separate program.
