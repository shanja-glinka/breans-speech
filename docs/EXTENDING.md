# Extending

Read [the architecture](ARCHITECTURE.md) first. Most extensions need no change in the service core.

## Add a model for an engine we have

1. Add `catalogue/<id>.json`. Copy an existing entry. A URL must contain a commit, not a branch name.
2. Fill in `sha256` and `bytes` from the files you downloaded and checked yourself.
3. Measure it:

   ```sh
   uv run eval/data.py .scratch/eval
   uv run eval/run.py .scratch/eval --name <id> --languages ru,en -- WORKER run --protocol 1 --asset model=...
   ```

4. Commit the file from `eval/results` and copy its numbers into `evidence`.
5. Run `go test ./...`. It checks the entry and tells you to refresh the generated documents.

A model needs a licence that allows this use. Write it in `license` and link the source.

## Add an engine

1. Create `engines/<name>` with the crate `breans-worker` from `engines/sdk`. Implement three functions: `describe`, `load`, `transcribe`. The SDK handles the pipes, the limits and the memory guard.
2. Run the conformance suite against it. See [engines/README.md](../engines/README.md).
3. Add its licence texts to `engines/pack.py` and the crate to `engines.yml`.
4. Publish a tag `engines-v*`. Copy the printed entries into `catalogue/engines.json`.
5. Add at least one model that uses it.

A worker in another language is fine. The [worker protocol](../contract/worker-protocol.md) is the whole contract.

## Add a setting

- **For one engine:** declare it in the worker and in the catalogue entry under `settings`. The CLI, the API and the documents pick it up.
- **For the service:** declare it once in `internal/adapters/settings/schema.go` with a type, a range, a default and one line of help.

## Add an operation

Speech synthesis is the example. An operation is a vertical slice:

1. **Contract:** the request, the result and the errors in `contract/openapi.yaml`, and new messages in the worker protocol if an engine takes part.
2. **Domain:** the types, the limits and the rules, with tests.
3. **Use case** in `internal/app`, with small interfaces for what it needs.
4. **Interfaces:** CLI, HTTP and MCP. A test fails when one of them misses the operation.
5. **Quality:** a measurement in `eval` and a page in `docs`.

Existing operations stay as they are. If you have to change them, the slice is cut in the wrong place.

## Change a decision

The reasons are in [docs/adr](adr). To change one, add a new record that replaces the old one, and update the architecture in the same commit.
