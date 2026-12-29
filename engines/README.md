# Engine packs

Run the following from the repository root with Rust, CMake, a C++ compiler,
Python 3.9 or later and Git available.

```sh
engines/pack.sh native
```

The target can also be the host Rust triple or one of `linux/amd64`,
`linux/arm64`, `darwin/amd64` and `darwin/arm64`. Each build must run on its
target. The pack version comes from Cargo. The handshake reports the upstream
engine version.

The script writes packs and standalone workers to `engines/target/packs`.
Archive checksums go to standard error. Standard output is a JSON array
for the engine catalogue. The store verifies and stages a single executable,
so each file pin describes the exact executable also found in the archive.
The workflow publishes both forms. Only system libraries are external.

Generate catalogue entries from a clean checkout. Each pack records the
revision and whether there were local engine changes. For an immutable
download origin, set `BREANS_ENGINE_BASE_URL` to the HTTPS directory serving
the published worker files directly. The default GitHub release links need
a store that permits GitHub's asset redirects. Check the origin and the
release tag before adding pins to the catalogue.

## CPU builds

Run Cargo from this directory so it reads the ggml flags in `.cargo/config.toml`.
The transcribe.cpp dynamic backends require loadable libraries alongside the
worker. The single-file build uses a baseline Rust launcher and checks AVX2,
FMA, F16C and SSE4.2 on x86-64 before loading any assets. TinyASR selects
kernels at runtime in the vendored `kernels.rs`.

## Local conformance

From this directory, the following commands test the packed workers. The
fixture downloader verifies the compressed bytes before extracting the models.
All model processes have a memory cap.

```sh
mkdir -p target
./pack.sh native > target/catalogue.json
python3 check_packs.py target/catalogue.json
python3 conformance/fixtures.py
cargo build --locked --release -p conformance
f=target/fixtures
target/release/conformance target/installed/breans-tinyasr \
  --asset model="$f/en-ru-uk.tzf" --asset vad="$f/silero_vad.onnx" \
  --asset lid="$f/tinylid.bin" --device cpu --language en "$f/english.wav"
target/release/conformance target/installed/breans-transcribe-cpp \
  --asset model="$f/gigaam-v4-e2e-rnnt-Q8_0.gguf" \
  --asset vad="$f/silero-vad-v6.2-F32.gguf" --device cpu --language en "$f/english.wav"
```

The detector uses the first 30 seconds of VAD-selected speech. It averages
language probabilities weighted by the number of samples in each window.
Silence produces an empty language and no confidence event. Transcribe.cpp
labels multilingual text in `done` by counting letters in each allowed
language's scripts. Ties follow the caller's order. No acoustic confidence
is available for this label.
