# wazero-libflac

[libFLAC](https://github.com/xiph/flac) (the reference FLAC library) compiled to a WebAssembly module for [wazero](https://wazero.io), with a standard toolchain (wasi-sdk) and stripped down to the stream decoder. Built for [DeskSafe](https://github.com/phsc84/DeskSafe), which uses it to measure the loudness of FLAC files for ReplayGain. DeskSafe reads and writes the tags itself, in Go; libFLAC's metadata functions aren't built.

## Status

| | |
|---|---|
| Upstream | libFLAC `1.5.0` (`1507800d`), see [`UPSTREAM.env`](UPSTREAM.env) |
| Toolchain | wasi-sdk 34 (`wasm32-wasip1`, WASI reactor), no compiler fork |
| setjmp/longjmp | Not used by libFLAC: no exception handling, no threads, no SIMD |
| Stripped to | The stream decoder (11 of libFLAC's source files) and a small C interface ([`shim/`](shim), ABI 1); no encoder, no Ogg, no metadata editing, no tools |
| Patches | 0 ([`patches/`](patches)) |
| Module size | About 65 KB |
| Verified | In wazero v1.12.0 ([`test/wazero`](test/wazero)): streams with known samples (16 and 24 bit, mono to 5.1) decode exactly; MD5 checked (match, mismatch, none); damaged frames counted; garbage, truncated and aborted streams handled. In CI also the output of the `flac` command at levels 0, 5 and 8 |
| Speed | 1 h of CD-quality FLAC in about 14–17 s in wazero, on a GitHub runner |
| Reproducible | Two builds give the same SHA-256 (checked in CI) |

**Runtime requirement:** none beyond wazero's core features.

## Layout

```
upstream/flac   upstream source, git submodule pinned to a release tag
patches/        numbered patches, each starting with why it is needed (none yet)
shim/           flac_shim.h/.c: the interface DeskSafe calls
build/          build.sh, common.sh (the same in all wazero forks), config.h, docker-build.sh,
                Dockerfile (pinned wasi-sdk)
test/wazero/    streams decoded in wazero (Go module) against the encoded samples
UPSTREAM.env    tracked upstream: repo, tag, commit, tag pattern
```

## How it is built

- wasi-sdk's `clang` compiles the decoder's sources directly ([`build/build.sh`](build/build.sh)); there is no CMake or configure step, because the target is fixed. [`build/config.h`](build/config.h) holds the answers configure would find: little endian, no Ogg, no assembly or intrinsics, no threads.
- `-O2 -fno-exceptions`, with unused functions removed at link time (`--gc-sections`, `--strip-all`).
- The shim is linked with the decoder into a reactor (`-mexec-model=reactor`) that exports only the shim's functions and `memory`.

## Usage

The module is a WASI reactor exporting `memory`, `_initialize`, `ds_abi_version`, `ds_open`, `ds_info`, `ds_decode`, `ds_buffer`, `ds_errors`, `ds_error` and `ds_close`. It imports one function, `env.ds_read(ptr, len) -> n`, through which the host passes the stream (`n` bytes read, 0 at the end, -1 to abort). `ds_decode` returns the frames of the next block as interleaved float32 at `ds_buffer`; `ds_close` reports whether the decoded audio matches the MD5 in STREAMINFO. Details are in [`shim/flac_shim.h`](shim/flac_shim.h). `ds_close` frees everything, so one instance can decode many streams.

The module needs no file system, environment or arguments. In wazero, provide `env.ds_read`, instantiate with `WithStartFunctions("_initialize")` and check `ds_abi_version` (currently 1).

## Build

```sh
git clone --recurse-submodules https://github.com/phsc84/wazero-libflac
cd wazero-libflac
build/docker-build.sh               # or: WASI_SDK=/path/to/wasi-sdk build/build.sh
cd test/wazero && go test ./...
```

A build takes a few seconds. Output: `out/libflac.wasm`, `out/VERSION`, `out/SHA256SUMS`.

## Releases

A release `v*` publishes `libflac.wasm`, `VERSION` and `SHA256SUMS`. Push a tag, or create the release in the GitHub UI: either way, `.github/workflows/build.yml` builds twice, checks that the SHA-256 matches, runs the tests and attaches the three files.

## Updates

A weekly workflow (`.github/workflows/upstream-check.yml`) opens an issue when libFLAC has a newer release or when [OSV.dev](https://osv.dev) lists an advisory for the pinned commit. Dependabot keeps the GitHub Actions, the Go test module and the build image up to date. To update libFLAC: move the submodule to the new tag, update `UPSTREAM.env`, check `build/config.h` and the source list against the new release, check that every patch is still needed, build, test, create a release.

## Credit

None taken over: the build, the shim and the tests are written for this repository.

## Licence

libFLAC is under the BSD-3-Clause licence of Xiph.Org ([`COPYING`](COPYING), from upstream's `COPYING.Xiph`); only the library is built, not the GPL command-line tools. The build scripts, the shim and the tests in this repository are under the same licence.
