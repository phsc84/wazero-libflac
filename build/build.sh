#!/usr/bin/env bash
# Builds libflac.wasm: the libFLAC stream decoder (upstream/flac + patches/)
# and the shim (shim/) as a WASI preview 1 reactor module, compiled with
# wasi-sdk's clang directly from a fixed list of sources (no CMake: the
# target is fixed, see build/config.h).
#
# Usage:  build/build.sh            (needs WASI_SDK and git)
#         build/docker-build.sh     (same, inside the pinned container)
#
# Output: out/libflac.wasm, out/VERSION, out/SHA256SUMS
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
WASI_SDK="${WASI_SDK:-/opt/wasi-sdk}"
WORK="${WORK:-$ROOT/work}"
OUT="${OUT:-$ROOT/out}"

CC="$WASI_SDK/bin/clang"
[ -x "$CC" ] || [ -x "$CC.exe" ] || { echo "wasi-sdk not found in $WASI_SDK (set WASI_SDK)" >&2; exit 1; }

# No exceptions, no threads, no SIMD: libFLAC's decoder needs none of them.
CFLAGS_COMMON="-O2 -fno-exceptions -ffunction-sections -fdata-sections"

# The decoder's sources; the encoder, metadata editing and Ogg aren't built.
SOURCES="bitmath bitreader cpu crc fixed float format lpc md5 memory stream_decoder"

rm -rf "$WORK" "$OUT"
mkdir -p "$WORK" "$OUT"

echo "== copy upstream and apply patches"
git -C "$ROOT/upstream/flac" archive --format=tar HEAD | tar -x -C "$WORK" --one-top-level=flac
for p in "$ROOT"/patches/*.patch; do
  [ -e "$p" ] || continue
  echo "   $(basename "$p")"
  patch -d "$WORK/flac" -p1 --forward --batch --quiet < "$p"
done

echo "== compile and link libflac.wasm (reactor)"
files=()
for s in $SOURCES; do files+=("$WORK/flac/src/libFLAC/$s.c"); done
"$CC" --target=wasm32-wasip1 $CFLAGS_COMMON \
  -mexec-model=reactor \
  -DHAVE_CONFIG_H -DFLAC__NO_DLL -DNDEBUG \
  -I "$ROOT/build" -I "$WORK/flac/include" -I "$WORK/flac/src/libFLAC/include" -I "$ROOT/shim" \
  -Wno-unused-command-line-argument \
  "$ROOT/shim/flac_shim.c" "${files[@]}" \
  -Wl,--gc-sections -Wl,--strip-all \
  -o "$OUT/libflac.wasm"

echo "== VERSION and SHA256SUMS"
{
  echo "upstream: libFLAC $(sed -n 's/^tag=//p' "$ROOT/UPSTREAM.env") ($(git -C "$ROOT/upstream/flac" rev-parse HEAD))"
  echo "fork: $(git -C "$ROOT" describe --tags --always --dirty 2>/dev/null || echo unknown) ($(git -C "$ROOT" rev-parse --verify -q HEAD || echo none))"
  echo "toolchain: $(head -1 "$WASI_SDK/VERSION" | sed 's/^/wasi-sdk /')"
  echo "flags: $CFLAGS_COMMON, wasm32-wasip1, reactor, decoder only"
  echo "patches: $(ls "$ROOT"/patches/*.patch 2>/dev/null | wc -l)"
} > "$OUT/VERSION"
(cd "$OUT" && sha256sum libflac.wasm > SHA256SUMS)

cat "$OUT/VERSION"
cat "$OUT/SHA256SUMS"
ls -l "$OUT/libflac.wasm"
