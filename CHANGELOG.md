# Changelog

## 0.2.0

- Configurable parallel recognition with one bounded priority queue and independent workers.
- Private inference mode, worker load in status and a Go client for managed Unix sockets.

## 0.1.0

- Transcription of recordings from the command line, through MCP and through a local API.
- Engines: TinyASR and transcribe.cpp. Models: TinyASR for 75 languages, GigaAM v4 for Russian and English.
- Language detection, choice of a model with reasons, installation of models on first use.
- Named limits. A result says when only a part of the recording was processed.
