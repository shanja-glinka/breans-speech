#!/bin/sh
# Runs inside the manylinux container, so that the dynamic worker needs only glibc 2.28.
# Usage: docker run --rm -v "$PWD:/work" -w /work/engines IMAGE ./pack-linux.sh TARGET > catalogue.json
set -eu
exec 3>&1 1>&2
git config --global --add safe.directory /work
/opt/python/cp312-cp312/bin/pip install --quiet cmake==4.2.1
export PATH="/opt/python/cp312-cp312/bin:$HOME/.cargo/bin:$PATH"
# rustup verifies the toolchain it downloads. rust-toolchain.toml names the version.
curl --proto '=https' --tlsv1.2 -fsSL https://sh.rustup.rs | sh -s -- -y --profile minimal --default-toolchain none
rustup toolchain install
exec ./pack.sh "$1" >&3
