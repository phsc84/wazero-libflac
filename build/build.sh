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

NAME=libflac
. "$(dirname "$0")/common.sh"

# No exceptions, no threads, no SIMD: libFLAC's decoder needs none of them.
CFLAGS_COMMON="-O2 -fno-exceptions -ffunction-sections -fdata-sections"

# The decoder's sources; the encoder, metadata editing and Ogg aren't built.
SOURCES="bitmath bitreader cpu crc fixed float format lpc md5 memory stream_decoder"

start
unpack_submodule flac

echo "== compile and link libflac.wasm (reactor)"
files=()
for s in $SOURCES; do files+=("$WORK/src/src/libFLAC/$s.c"); done
"$WASI_SDK/bin/clang" --target=wasm32-wasip1 $CFLAGS_COMMON \
  -mexec-model=reactor \
  -DHAVE_CONFIG_H -DPACKAGE_VERSION="\"$(pinned tag)\"" -DFLAC__NO_DLL -DNDEBUG \
  -I "$ROOT/build" -I "$WORK/src/include" -I "$WORK/src/src/libFLAC/include" -I "$ROOT/shim" \
  -Wno-unused-command-line-argument \
  "$ROOT/shim/flac_shim.c" "${files[@]}" \
  -Wl,--gc-sections -Wl,--strip-all \
  -o "$OUT/$NAME.wasm"

finish "libFLAC $(submodule_version flac)" "$CFLAGS_COMMON, wasm32-wasip1, reactor, decoder only"
