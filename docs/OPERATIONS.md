# Running the service

## One instance

An instance is a folder with a socket, settings, models and a lock. The default is `~/Library/Application Support/breans-speech` on macOS and `~/.local/share/breans-speech` on Linux. `BREANS_SPEECH_HOME` names another one. The folder must be private: `chmod 700`.

The first command starts the service. It exits after a quiet period. A product that embeds it runs its own instance:

```sh
BREANS_SPEECH_HOME=/var/lib/product/speech breans-speech serve --idle-exit 0
```

## Policy for a server

`policy.toml` belongs to the operator. A request cannot go around it.

```toml
allowed_engines = ["tinyasr"]
allow_downloads = false
memory_cap_mb = 500
max_seconds = 300
```

With downloads off, install the models before you turn the policy on.

## Capacity

Measured with TinyASR on two cores of a 2014 Xeon at the lowest priority:

| Speech | Time | Peak memory |
|---|---|---|
| 15 seconds | 3 seconds | 90 MB |
| 208 seconds | 29 to 41 seconds | 130 MB |

One recording is processed at a time. Dictation goes first, then voice messages, then long files.

## Settings

`breans-speech settings explain` prints every value and where it came from: the default, the catalogue, `settings.toml`, the environment or the request. A changed file takes effect at the next command: the service finishes its work and restarts.

## Diagnosis

`breans-speech doctor` starts each installed engine, checks the decoder, the disk and the policy, and prints one fix for each problem.

The service writes no recognised text, no audio and no vocabulary to any log. A finished result that nobody collects is deleted after 15 minutes.

## Updates

Clients compare versions. An older service finishes its accepted jobs, hands over the results and lets the newer one start. Models stay.
