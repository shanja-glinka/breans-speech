"""Pack native workers from a locked Cargo graph. The store owns installation.

Only OS libraries may be external. Archive ordering and metadata are fixed.
The pack tests verify the archive, catalogue pins and installed handshake.
"""

import gzip
import hashlib
import io
import json
import os
import re
import subprocess
import sys
import tarfile
from pathlib import Path

OUT = Path("target/packs")
REPO = "https://" + Path("../go.mod").read_text().split()[1]
# The oldest C library the dynamic worker may need: Debian 10, RHEL 8, Ubuntu 20.04.
MAX_GLIBC = (2, 28)
FORMATS = {"tinyasr": ["tzf", "onnx", "bin"], "transcribe-cpp": ["gguf"]}


def output(*args):
    return subprocess.check_output(args, text=True).strip()


def check_linkage(binary, platform):
    # The supervisor stages only one executable and does not set a library path.
    if platform.startswith("darwin/"):
        lines = output("otool", "-L", binary).splitlines()[1:]
        unexpected = [s for s in lines if not s.strip().startswith(("/usr/lib/", "/System/Library/"))]
    else:
        needed = re.findall(r"NEEDED.*?\[(.*?)\]", output("readelf", "-d", binary))
        system = {"libc.so.6", "libm.so.6", "libdl.so.2", "libpthread.so.0",
                  "libgcc_s.so.1", "libstdc++.so.6", "librt.so.1",
                  "ld-linux-x86-64.so.2", "ld-linux-aarch64.so.1"}
        unexpected = sorted(set(needed) - system)
        versions = {tuple(map(int, v.split("."))) for v in re.findall(r"GLIBC_(\d+\.\d+)", output("readelf", "-V", binary))}
        if versions and max(versions) > MAX_GLIBC:
            raise ValueError(f"{binary.name} needs glibc {max(versions)}. Build it in the container of engines.yml")
    if unexpected:
        raise ValueError(f"{binary.name} needs unbundled libraries: {unexpected}")


def dependencies(metadata, root):
    packages = {p["id"]: p for p in metadata["packages"]}
    nodes = {n["id"]: n["dependencies"] for n in metadata["resolve"]["nodes"]}
    seen = set()
    todo = [root]
    while todo:
        key = todo.pop()
        if key not in seen:
            seen.add(key)
            todo.extend(nodes[key])
            yield packages[key]


def notices(metadata, package):
    rust = Path(output("rustc", "--print", "sysroot")) / "share/doc/rust"
    files = {"licenses/sdk/LICENSE": Path("../LICENSE").read_bytes(),
             "licenses/rust/COPYRIGHT-library.html": (rust / "COPYRIGHT-library.html").read_bytes()}
    for path in (rust / "licenses").glob("*.txt"):
        files["licenses/rust/" + path.name] = path.read_bytes()
    for dep in dependencies(metadata, package["id"]):
        name = dep["name"]
        if name.startswith("breans-"):
            continue
        folder = Path(dep["manifest_path"]).parent
        prefix = f"licenses/{name}-{dep['version']}/"
        texts = [f for f in folder.glob("LICENSE*") if f.is_file()]
        if not texts:
            raise ValueError(f"Missing licence for {name}")
        for path in texts:
            files[prefix + path.name] = path.read_bytes()
        if name == "transcribe-cpp-sys":
            for path in ("THIRD-PARTY-LICENSES.md", "ggml/LICENSE",
                         "src/third_party/miniz/LICENSE", "src/third_party/silero_vad/LICENSE"):
                files[prefix + path] = (folder / path).read_bytes()
            # This kernel's notice is embedded in the translation unit.
            kernel = folder / "ggml/src/ggml-cpu/llamafile/sgemm.cpp"
            notice = kernel.read_text().split("\n\n", 1)[0]
            if "Permission is hereby granted" not in notice:
                raise ValueError("Check the llamafile licence")
            files[prefix + "LICENSE.llamafile"] = (notice + "\n").encode()
    return files


def upstream(name, metadata):
    if name == "tinyasr":
        pin = re.search(r"(https://github.com/\S+) at commit `([a-f0-9]{40})`",
                        Path("tinyasr/vendor/README.md").read_text())
        if not pin:
            raise ValueError("Cannot find TinyASR vendor revision")
        return " ".join(pin.groups())
    dep = next(p for p in metadata["packages"] if p["name"] == "transcribe-cpp-sys")
    info = Path(dep["manifest_path"]).with_name(".cargo_vcs_info.json")
    return dep["repository"] + " " + json.loads(info.read_bytes())["git"]["sha1"]


def archive(path, files, executable):
    temp = path.with_suffix(".tmp")
    with temp.open("wb") as raw, gzip.GzipFile(filename="", fileobj=raw, mode="wb", mtime=0) as compressed:
        with tarfile.open(fileobj=compressed, mode="w", format=tarfile.USTAR_FORMAT) as tar:
            for name, data in sorted(files.items()):
                entry = tarfile.TarInfo(name)
                entry.mode = 0o755 if name == executable else 0o644
                entry.size = len(data)
                entry.uid = entry.gid = entry.mtime = 0
                tar.addfile(entry, io.BytesIO(data))
    temp.replace(path)
    return hashlib.sha256(path.read_bytes()).hexdigest()


def worker_pin(path, data, commit, version):
    # Version 1 of the store stages the exact bytes it downloads. A tarball
    # cannot serve as that executable, even when it contains only one program.
    dest = path.with_name(path.name.removesuffix(".tar.gz") + "-" + commit)
    dest.write_bytes(data)
    dest.chmod(0o755)
    tag = os.environ.get("GITHUB_REF", "").removeprefix("refs/tags/")
    if not tag.startswith("engines-v"):
        tag = "engines-v" + version
    base = os.environ.get("BREANS_ENGINE_BASE_URL", f"{REPO}/releases/download/{tag}")
    return dict(name=dest.name, asset="worker", url=f"{base.rstrip('/')}/{dest.name}",
                bytes=len(data), sha256=hashlib.sha256(data).hexdigest())


def pack(name, metadata, platform, commit, dirty, static):
    executable = "breans-" + name
    target = Path(metadata["target_directory"])
    binary = (target / static if static and name == "tinyasr" else target) / "release" / executable
    check_linkage(binary, platform)
    package = next(p for p in metadata["packages"] if p["name"] == executable)
    ready = json.loads(output(binary, "describe"))
    if ready["engine"]["name"] != name or ready["protocol"] != 1:
        raise ValueError(f"Unexpected handshake from {executable}")
    version = package["version"]
    cpu = []
    if platform.endswith("/amd64") and name == "transcribe-cpp":
        cpu = ["sse4.2", "avx2", "fma", "f16c"]
    manifest = dict(name=name, version=version, protocol=ready["protocol"], platform=platform,
                    min_cpu_features=cpu, formats=FORMATS[name], license=package["license"],
                    executable=executable)
    command = f"engines/pack.sh {platform}"
    source = (f"Repository: {REPO}\nCommit: {commit}\n"
              f"Local engine changes: {dirty}\nUpstream: {upstream(name, metadata)}\n"
              f"Engine version: {ready['engine']['version']}\nBuild: {command}\n"
              f"From a source archive: cd engines && cargo build --locked --release -p {executable}\n"
              f"Toolchain: {output('rustc', '--version')}\n")
    files = notices(metadata, package)
    files["LICENSE"] = Path("tinyasr/LICENSE" if name == "tinyasr" else "../LICENSE").read_bytes()
    files["SOURCE.txt"] = source.encode()
    files["manifest.json"] = (json.dumps(manifest, indent=2, sort_keys=True) + "\n").encode()
    files[executable] = binary.read_bytes()
    path = OUT / f"breans-engine-{name}-{version}-{platform.replace('/', '-')}.tar.gz"
    digest = archive(path, files, executable)
    print(f"{digest}  {path.name}", file=sys.stderr)
    return dict(name=name, platform=platform, protocol=ready["protocol"], revision=commit,
                license=package["license"], formats=FORMATS[name], source=f"{REPO}/tree/{commit}",
                build=command, file=worker_pin(path, files[executable], commit, version))


def main(host, platform, static=""):
    metadata = json.loads(output("cargo", "metadata", "--locked", "--format-version", "1",
                                 "--filter-platform", host))
    commit = output("git", "rev-parse", "HEAD")
    dirty = bool(output("git", "--no-optional-locks", "status", "--porcelain", "--", "."))
    OUT.mkdir(parents=True, exist_ok=True)
    entries = [pack(name, metadata, platform, commit, dirty, static) for name in FORMATS]
    print(json.dumps(entries, indent=2))


if __name__ == "__main__":
    main(*sys.argv[1:])
