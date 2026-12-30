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

The default is one worker. For a server, set `workers = 3` and `queue_length = 12` in `settings.toml`, or use the corresponding environment variables. Each free worker takes the next job. Dictation goes first, then voice messages, then long files. Within each class the oldest goes first. A full queue rejects new work with HTTP 429. Identical audio with identical options can still join work in progress.

Budget for one memory cap per worker plus decoders, mapped files and the service. Start small and bound the whole service with your supervisor. Check `active`, `workers` and `queue` at `GET /v1/status`. Stop the standalone service before switching modes.

## Private server over SSH

Run as a dedicated account. Install the packs with downloads enabled, stop the local service, then apply the policy above. For long recordings omit the example 300-second ceiling. Supervise the following command with automatic restart:

```sh
BREANS_SPEECH_HOME=/var/lib/speech BREANS_SPEECH_WORKERS=3 \
  breans-speech serve --idle-exit 0 --inference-only
```

This mode allows status, transcription and individual job operations. It blocks settings, model management, diagnostics and remote drain. Stop it through the supervisor once active jobs, waiting jobs and pending results are zero. Keep the socket private. Anyone with access belongs to the same trust domain.

For a Linux client with OpenSSH and socat, restrict a dedicated public key on the server to this forced command in `authorized_keys`:

```text
restrict,command="/usr/bin/socat STDIO UNIX-CONNECT:/var/lib/speech/service.sock" ssh-ed25519 PUBLIC_KEY
```

On the client, configure an SSH alias `speech-host` for that account with its dedicated identity, `IdentitiesOnly yes`, `BatchMode yes`, `StrictHostKeyChecking yes`, a verified host key, `ConnectTimeout 5`, `ServerAliveInterval 5` and `ServerAliveCountMax 2`. For connection reuse set `ControlMaster auto`, a private `ControlPath` and `ControlPersist 60`. Run the listener as the client user in a private directory with a supervisor:

```sh
umask 077
socat UNIX-LISTEN:recognition.sock,unlink-early,fork,mode=0600 EXEC:'ssh -T speech-host'
```

Point curl at that socket or use `client.Attach(ctx, absoluteSocketPath, serverVersion)` with the exact version reported by the server. Each new connection can restore the SSH session. The Go client retries interrupted reads with bounded backoff. It never starts a local engine or replays an upload automatically. A service restart preserves finished results until confirmation or expiry. Unfinished work can fail.

## Settings

`breans-speech settings explain` prints every value and where it came from: the default, the catalogue, `settings.toml`, the environment or the request. A changed file takes effect at the next command: the service finishes its work and restarts.

## Diagnosis

`breans-speech doctor` starts each installed engine, checks the decoder, the disk and the policy, and prints one fix for each problem.

The service writes no recognised text, no audio and no vocabulary to any log. A finished result that nobody collects is deleted after 15 minutes.

## Updates

Clients compare versions. An older service finishes its accepted jobs, hands over the results and lets the newer one start. Models stay.
