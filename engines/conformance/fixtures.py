"""Fetch the pinned CI inputs. Check transferred bytes before decompressing."""

import gzip
import hashlib
import json
import shutil
import subprocess
from pathlib import Path

DEST = Path("target/fixtures")
SPEECH = {
    "name": "english.wav",
    "url": "https://raw.githubusercontent.com/ggml-org/whisper.cpp/a8d002cfd879315632a579e73f0148d06959de36/samples/jfk.wav",
    "bytes": 352078,
    "sha256": "59dfb9a4acb36fe2a2affc14bacbee2920ff435cb13cc314a08c13f66ba7860e",
}


def fetch(pin):
    dest = DEST / pin["name"]
    tmp = dest.with_suffix(".part")
    subprocess.run(["curl", "--fail", "--silent", "--show-error", "--location",
                    "--proto", "=https", "--retry", "3", "--max-time", "600",
                    "--max-filesize", str(pin["bytes"]), "--output", tmp, pin["url"]], check=True)
    digest = hashlib.sha256()
    with tmp.open("rb") as src:
        for chunk in iter(lambda: src.read(1024 * 1024), b""):
            digest.update(chunk)
    if tmp.stat().st_size != pin["bytes"] or digest.hexdigest() != pin["sha256"]:
        raise ValueError(f"Pin mismatch for {dest.name}")
    if pin.get("encoding") == "gzip":
        with gzip.open(tmp, "rb") as src, dest.open("wb") as out:
            shutil.copyfileobj(src, out)
        tmp.unlink()
    elif not pin.get("encoding"):
        tmp.replace(dest)
    else:
        raise ValueError(f"Unknown encoding for {dest.name}")


def pins():
    result = {}
    for model, variant in (("tinyasr", "en-ru-uk"), ("language-detector", "default"),
                           ("gigaam-v4-ru-en", "q8")):
        data = json.loads(Path(f"../catalogue/{model}.json").read_bytes())
        chosen = next(v for v in data["variants"] if v["id"] == variant)
        for pin in data["shared_files"] + chosen["files"]:
            if Path(pin["name"]).name != pin["name"] or result.setdefault(pin["name"], pin) != pin:
                raise ValueError(f"Invalid or conflicting asset in {model}")
    return result.values()


if __name__ == "__main__":
    DEST.mkdir(parents=True, exist_ok=True)
    for item in [SPEECH, *pins()]:
        fetch(item)
