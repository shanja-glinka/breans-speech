# Accuracy and memory

`eval` measures a worker on public recordings through the worker protocol. A model enters the catalogue with a result file from here.

```sh
uv run eval/data.py .scratch/eval                 # download and prepare, about 1 GB
uv run eval/run.py .scratch/eval --name NAME --languages ru,en -- WORKER run --protocol 1 --asset ...
```

| Set | Content | Source |
|---|---|---|
| `fleurs-ru`, `fleurs-en`, `fleurs-de`, `fleurs-kk` | Read sentences, one speaker for each | [FLEURS](https://huggingface.co/datasets/google/fleurs), test part, CC BY 4.0 |
| `ru-babble-10db` | `fleurs-ru` with four other voices, 10 dB quieter | Made by `data.py` with a fixed seed |
| `podlodka-ru` | Developers talking in a podcast | [podlodka_speech](https://huggingface.co/datasets/bond005/podlodka_speech) |
| `long-5min-ru` | The same podcast joined into five-minute recordings | Made by `data.py` |
| `no-speech` | Silence, noise, clicks, hum, tones | Made by `data.py` |

**WER** is the share of words that were replaced, lost or added. Case and punctuation are ignored, `ё` counts as `е`. References with digits are left out, because models write numbers in different ways. Texts for `no-speech` must be empty.

Loudness is normalised as in the service. Differences below one point on these sets mean nothing.
