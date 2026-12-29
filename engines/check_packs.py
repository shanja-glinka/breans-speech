"""Check pack contents and stage the verified executables for conformance."""

import hashlib
import json
import subprocess
import sys
import tarfile
from pathlib import Path

STAGE = Path("target/installed")


def check(entry):
    pin = entry["file"]
    worker = Path("target/packs") / pin["name"]
    assert not pin.get("encoding") and entry["revision"] in pin["url"]
    assert worker.stat().st_size == pin["bytes"]
    assert hashlib.sha256(worker.read_bytes()).hexdigest() == pin["sha256"]
    path = worker.with_name(worker.name.removesuffix("-" + entry["revision"]) + ".tar.gz")
    assert path.read_bytes()[4:8] == bytes(4)
    name = entry["name"]
    binary = f"breans-{name}"
    with tarfile.open(path, "r:gz") as archive:
        names = archive.getnames()
        assert names == sorted(set(names))
        for item in archive.getmembers():
            assert item.isfile() and item.size > 0
            assert not item.name.startswith("/") and ".." not in item.name.split("/")
            assert item.uid == item.gid == item.mtime == 0
            assert item.mode == (0o755 if item.name == binary else 0o644)
        assert "LICENSE" in names and "licenses/sdk/LICENSE" in names
        assert "licenses/rust/COPYRIGHT-library.html" in names
        assert any(n.startswith("licenses/serde-") for n in names)
        assert any(n.startswith("licenses/tinyasr-") for n in names) == (name == "tinyasr")
        assert any(n.endswith("ggml/LICENSE") for n in names) == (name == "transcribe-cpp")
        source = archive.extractfile("SOURCE.txt").read().decode()
        assert entry["revision"] in source and entry["build"] in source and "Upstream:" in source
        manifest = json.load(archive.extractfile("manifest.json"))
        for key in ("name", "platform", "protocol", "formats", "license"):
            assert manifest[key] == entry[key]
        assert manifest["version"] in path.name and manifest["executable"] == binary
        needs_avx2 = name == "transcribe-cpp" and entry["platform"].endswith("/amd64")
        assert ("avx2" in manifest["min_cpu_features"]) == needs_avx2
        dest = STAGE / binary
        dest.write_bytes(archive.extractfile(binary).read())
        assert dest.read_bytes() == worker.read_bytes()
        dest.chmod(0o755)
    ready = json.loads(subprocess.check_output([dest, "describe"]))
    assert ready["protocol"] == entry["protocol"] and ready["engine"]["name"] == name


if __name__ == "__main__":
    STAGE.mkdir(parents=True, exist_ok=True)
    entries = json.loads(Path(sys.argv[1]).read_bytes())
    assert sorted(e["name"] for e in entries) == ["tinyasr", "transcribe-cpp"]
    for engine in entries:
        check(engine)
