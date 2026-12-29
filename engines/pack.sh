#!/bin/sh
# Build from the workspace so Cargo reads the portable ggml configuration.
set -eu
cd "$(dirname "$0")"
host=$(rustc -vV | sed -n 's/^host: //p')
case "$host" in
    x86_64-apple-darwin) platform=darwin/amd64 ;;
    aarch64-apple-darwin) platform=darwin/arm64 ;;
    x86_64-unknown-linux-gnu) platform=linux/amd64 ;;
    aarch64-unknown-linux-gnu) platform=linux/arm64 ;;
    *) echo "Unsupported build host: $host" >&2; exit 2 ;;
esac
if [ "$#" -ne 1 ]; then
    echo "Usage: engines/pack.sh $platform" >&2
    exit 2
fi
case "$1" in
    "$platform"|"$host"|"$(echo "$platform" | tr / -)"|native) ;;
    *) echo "Engine packs require a native build on $1. This host is $platform." >&2; exit 2 ;;
esac

# A target-cpu override could introduce unsupported instructions before main.
unset CARGO_ENCODED_RUSTFLAGS CMAKE_ARGS TRANSCRIBE_CMAKE_ARGS
export CARGO_TARGET_DIR="$PWD/target/pack"
export SOURCE_DATE_EPOCH=$(git log -1 --format=%ct)
root=$(cd .. && pwd -P)
registry=${CARGO_HOME:-"$HOME/.cargo"}
export RUSTFLAGS="--remap-path-prefix=$root=. --remap-path-prefix=$registry=cargo"
export CFLAGS="-ffile-prefix-map=$root=. -ffile-prefix-map=$registry=cargo"
export CXXFLAGS="$CFLAGS"
cargo build --release --locked -p breans-transcribe-cpp
case "$platform" in
    linux/*)
        # A static program runs on any distribution, however old its C library is.
        static=${host%-gnu}-musl
        rustup target add "$static" >&2
        upper=$(echo "$static" | tr 'a-z-' 'A-Z_')
        export "CARGO_TARGET_${upper}_LINKER=rust-lld"
        cargo build --release --locked -p breans-tinyasr --target "$static"
        ;;
    *)
        static=
        cargo build --release --locked -p breans-tinyasr
        ;;
esac
exec python3 pack.py "$host" "$platform" "$static"
