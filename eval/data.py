# /// script
# requires-python = ">=3.10"
# dependencies = ["numpy", "soundfile", "soxr", "pyarrow"]
# ///
"""Downloads the public recordings of the evaluation and makes the noisy, long and silent sets."""

import csv
import io
import json
import pathlib
import sys
import tarfile
import urllib.request

import numpy as np
import pyarrow.parquet as pq
import soundfile as sf
import soxr

RATE = 16000
HUB = "https://huggingface.co/datasets/"
# The archives are large. The first part of each holds enough sentences.
FLEURS = {"ru_ru": ("fleurs-ru", 150_000_000, 200), "en_us": ("fleurs-en", 125_000_000, 200),
          "de_de": ("fleurs-de", 45_000_000, 60), "kk_kz": ("fleurs-kk", 45_000_000, 60)}


def fetch(url, path, limit=None):
    if path.exists():
        return
    request = urllib.request.Request(url, headers={"Range": f"bytes=0-{limit - 1}"} if limit else {})
    part = path.with_suffix(path.suffix + ".part")
    with urllib.request.urlopen(request) as response, open(part, "wb") as out:
        while block := response.read(1 << 20):
            out.write(block)
    part.rename(path)


def normalise(samples):
    """The same rule as the service: RMS towards -20 dB, no clipping, gain at most 16."""
    peak = np.abs(samples).max()
    if peak == 0:
        return samples
    rms = np.sqrt((samples ** 2).mean())
    return samples * min(16, 1 / peak, 0.1 / rms)


class Writer:
    def __init__(self, root):
        self.root, self.items = root, []

    def add(self, name, samples, reference):
        folder = self.root / name
        folder.mkdir(exist_ok=True)
        path = folder / f"{sum(i['set'] == name for i in self.items)}.wav"
        sf.write(path, np.clip(normalise(samples), -1, 1), RATE, subtype="PCM_16")
        self.items.append({"set": name, "file": str(path.relative_to(self.root)), "reference": reference,
                           "seconds": len(samples) / RATE})


def fleurs(root, out):
    speech = {}
    for code, (name, size, count) in FLEURS.items():
        base = f"{HUB}google/fleurs/resolve/main/data/{code}/"
        table, archive = root / f"{code}.tsv", root / f"{code}.tar.gz"
        fetch(base + "test.tsv", table)
        fetch(base + "audio/test.tar.gz", archive, size)
        rows = {r[1]: (r[0], r[2]) for r in csv.reader(open(table), delimiter="\t", quoting=csv.QUOTE_NONE)}
        seen = set()
        speech[name] = []
        try:
            with tarfile.open(archive, "r|gz") as tar:
                for member in tar:
                    row = rows.get(pathlib.PurePath(member.name).name)
                    if row is None or row[0] in seen:
                        continue
                    seen.add(row[0])
                    samples, _ = sf.read(io.BytesIO(tar.extractfile(member).read()), dtype="float32")
                    speech[name].append((samples, row[1]))
                    out.add(name, samples, row[1])
                    if len(seen) >= count:
                        break
        except (EOFError, tarfile.ReadError):
            pass  # The archive is cut on purpose.
    return speech["fleurs-ru"]


def babble(russian, out):
    random = np.random.default_rng(7)
    for samples, reference in russian[:120]:
        noise = np.zeros_like(samples)
        for other in random.choice(len(russian), 4, replace=False):
            noise += np.resize(russian[other][0], len(samples))
        noise *= np.sqrt((samples ** 2).mean() / ((noise ** 2).mean() + 1e-9)) * 10 ** (-10 / 20)
        out.add("ru-babble-10db", samples + noise, reference)


def podcast(root, out):
    joined, texts, size = [], [], 0
    for part in ("test", "train"):
        path = root / f"podlodka-{part}.parquet"
        fetch(f"{HUB}bond005/podlodka_speech/resolve/main/data/{part}-00000-of-00001.parquet", path)
        for row in pq.read_table(path).to_pylist():
            samples, rate = sf.read(io.BytesIO(row["audio"]["bytes"]), dtype="float32")
            samples = soxr.resample(samples if samples.ndim == 1 else samples.mean(1), rate, RATE)
            out.add("podlodka-ru", samples, row["transcription"])
            # A worker takes at most five minutes in one request.
            if size + len(samples) > 295 * RATE:
                out.add("long-5min-ru", np.concatenate(joined), " ".join(texts))
                joined, texts, size = [], [], 0
            joined += [samples, np.zeros(RATE * 2 // 5, "float32")]
            texts.append(row["transcription"])
            size += len(samples) + RATE * 2 // 5


def silence(out):
    random = np.random.default_rng(3)
    for seconds in (2, 5, 15):
        count = seconds * RATE
        time = np.arange(count) / RATE
        clicks = np.zeros(count)
        for _ in range(seconds * 5):
            at = random.integers(0, count - 400)
            clicks[at:at + 400] += random.normal(0, 0.3, 400) * np.exp(-np.arange(400) / 60)
        chord = sum(0.12 * np.sin(2 * np.pi * f * time) * (np.sin(1.6 * np.pi * time) > 0) for f in (262, 330, 392))
        for samples in (np.zeros(count), random.normal(0, 0.001, count), random.normal(0, 0.06, count), clicks,
                        0.18 * np.sin(100 * np.pi * time) + random.normal(0, 0.01, count), chord):
            out.add("no-speech", samples.astype("float32"), "")


def main():
    root = pathlib.Path(sys.argv[1])
    root.mkdir(parents=True, exist_ok=True)
    out = Writer(root)
    babble(fleurs(root, out), out)
    podcast(root, out)
    silence(out)
    (root / "index.json").write_text(json.dumps(out.items, ensure_ascii=False))
    for name in dict.fromkeys(i["set"] for i in out.items):
        chosen = [i["seconds"] for i in out.items if i["set"] == name]
        print(f"{name:16} {len(chosen):4} recordings {sum(chosen) / 60:6.1f} min")


main()
