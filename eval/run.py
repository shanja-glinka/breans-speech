# /// script
# requires-python = ">=3.10"
# dependencies = ["numpy", "soundfile"]
# ///
"""Runs one worker over the prepared recordings and writes its word error rates, speed and memory."""

import argparse
import json
import pathlib
import platform
import re
import subprocess
import sys
import threading
import time

import soundfile as sf


def words(text):
    return re.sub(r"[^\w\s']", " ", text.lower().replace("ё", "е").replace("’", "'")).split()


def errors(reference, heard):
    row = list(range(len(heard) + 1))
    for i, expected in enumerate(reference, 1):
        last, row = row, [i]
        for j, actual in enumerate(heard, 1):
            row.append(min(last[j] + 1, row[-1] + 1, last[j - 1] + (expected != actual)))
    return row[-1]


class Worker:
    def __init__(self, command):
        self.process = subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE)
        self.ready = self.read()
        if self.ready["type"] != "ready":
            raise SystemExit(f"the worker did not start: {self.ready}")
        self.count, self.peak = 0, 0
        threading.Thread(target=self.watch, daemon=True).start()

    def read(self):
        line = self.process.stdout.readline()
        if not line:
            raise SystemExit(f"the worker ended with {self.process.wait()}")
        return json.loads(line)

    def watch(self):
        """Resident memory, including the mapped model."""
        while self.process.poll() is None:
            out = subprocess.run(["ps", "-o", "rss=", "-p", str(self.process.pid)], capture_output=True, text=True).stdout
            self.peak = max(self.peak, int(out or 0) // 1024)
            time.sleep(0.2)

    def transcribe(self, path, languages):
        samples, _ = sf.read(path, dtype="int16")
        self.count += 1
        header = {"type": "transcribe", "id": str(self.count), "samples": len(samples), "languages": languages,
                  "vocabulary": [], "settings": {}}
        self.process.stdin.write(json.dumps(header).encode() + b"\n")
        self.process.stdin.write(samples.astype("<i2").tobytes())
        self.process.stdin.flush()
        parts = []
        while (message := self.read())["type"] not in ("done", "error"):
            if message["type"] == "segment":
                parts.append(message["text"])
        if message["type"] == "error":
            raise SystemExit(f"{path}: {message}")
        return " ".join(parts), message["language"]


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("data", type=pathlib.Path)
    parser.add_argument("--name", required=True)
    parser.add_argument("--languages", default="", help="comma-separated; the sets of other languages are skipped")
    parser.add_argument("--every", type=int, default=1, help="use every n-th recording of the big sets")
    parser.add_argument("--texts", type=pathlib.Path, help="also write what was heard")
    split = sys.argv.index("--") if "--" in sys.argv else len(sys.argv)
    options = parser.parse_args(sys.argv[1:split])
    command = sys.argv[split + 1:]
    if not command:
        parser.error("give the worker command after --")
    languages = [code for code in options.languages.split(",") if code]
    worker = Worker(command)
    supported = languages or worker.ready["languages"]
    sets, heard, audio, busy, seen = {}, [], 0.0, 0.0, {}
    for item in json.loads((options.data / "index.json").read_text()):
        name = item["set"]
        code = {"fleurs-en": "en", "fleurs-de": "de", "fleurs-kk": "kk", "no-speech": supported[0]}.get(name, "ru")
        seen[name] = seen.get(name, -1) + 1
        if code not in supported or re.search(r"\d", item["reference"]) and name != "long-5min-ru":
            continue
        if item["seconds"] < 60 and name != "no-speech" and seen[name] % options.every:
            continue
        started = time.monotonic()
        text, language = worker.transcribe(options.data / item["file"], languages)
        busy += time.monotonic() - started
        audio += item["seconds"]
        entry = sets.setdefault(name, {"recordings": 0, "words": 0, "errors": 0, "empty": 0, "wrong_language": 0})
        entry["recordings"] += 1
        entry["empty"] += not text.strip()
        if name == "no-speech":
            continue
        expected = words(item["reference"])
        entry["words"] += len(expected)
        entry["errors"] += errors(expected, words(text))
        entry["wrong_language"] += language != code
        heard.append({"file": item["file"], "language": language, "text": text})
    for name, entry in sets.items():
        if entry["words"]:
            entry["wer"] = round(100 * entry["errors"] / entry["words"], 1)
    result = {"name": options.name, "engine": worker.ready["engine"], "languages": languages, "date": time.strftime("%Y-%m-%d"),
              "machine": f"{platform.system()} {platform.machine()}", "real_time_factor": round(busy / audio, 4),
              "peak_resident_mb": worker.peak, "sets": sets}
    print(json.dumps(result, indent=1))
    if options.texts:
        options.texts.write_text(json.dumps(heard, ensure_ascii=False, indent=0))


main()
