// Package test checks the built module (out/libflac.wasm) end to end with
// wazero: it decodes FLAC streams and compares the samples with the ones
// that were encoded, so a broken build, patch or toolchain update shows up
// as a mismatch. FLAC is lossless: every correct decoder returns exactly
// the encoded samples.
//
// Run after build/build.sh:  cd test && go test ./...
package test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

const (
	md5OK       = 0
	md5Mismatch = 1
	md5None     = 2
)

type info struct {
	rate, channels, bits, md5 int32
	total                     int64
}

type result struct {
	info    info
	samples []float32
	md5     int32
	errors  int32
}

var (
	runtime  wazero.Runtime
	compiled wazero.CompiledModule
)

// instance holds one module instance and the stream it reads.
type instance struct {
	mod api.Module
	src io.Reader
}

func load(t testing.TB) *instance {
	t.Helper()
	ctx := context.Background()
	if compiled == nil {
		wasm, err := os.ReadFile(filepath.Join("..", "out", "libflac.wasm"))
		if err != nil {
			t.Fatalf("build the module first (build/build.sh): %v", err)
		}
		runtime = wazero.NewRuntime(ctx)
		wasi_snapshot_preview1.MustInstantiate(ctx, runtime)
		in := &instance{}
		current = in
		_, err = runtime.NewHostModuleBuilder("env").
			NewFunctionBuilder().WithFunc(func(ctx context.Context, m api.Module, ptr, n uint32) int32 {
			return current.read(m, ptr, n)
		}).Export("ds_read").Instantiate(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if compiled, err = runtime.CompileModule(ctx, wasm); err != nil {
			t.Fatal(err)
		}
	}
	mod, err := runtime.InstantiateModule(ctx, compiled, wazero.NewModuleConfig().
		WithName("").WithStartFunctions("_initialize"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mod.Close(ctx) })
	if v := call(t, mod, "ds_abi_version"); v != 1 {
		t.Fatalf("ABI version %d", v)
	}
	return &instance{mod: mod}
}

// current is the instance whose stream ds_read serves (tests run one at a
// time).
var current *instance

func (in *instance) read(m api.Module, ptr, n uint32) int32 {
	if in.src == nil {
		return -1
	}
	buf := make([]byte, n)
	k, err := in.src.Read(buf)
	if k > 0 {
		m.Memory().Write(ptr, buf[:k])
		return int32(k)
	}
	if errors.Is(err, io.EOF) {
		return 0
	}
	return -1
}

func call(t testing.TB, m api.Module, name string, args ...uint64) int32 {
	t.Helper()
	r, err := m.ExportedFunction(name).Call(context.Background(), args...)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return int32(r[0])
}

// decode decodes a whole stream in a fresh instance.
func decode(t testing.TB, stream io.Reader) (result, error) {
	t.Helper()
	in := load(t)
	in.src = stream
	current = in
	var res result
	if rc := call(t, in.mod, "ds_open"); rc != 0 {
		return res, errors.New(message(t, in.mod))
	}
	mem := in.mod.Memory()
	p := uint32(call(t, in.mod, "ds_info"))
	b, _ := mem.Read(p, 24)
	le := binary.LittleEndian
	res.info = info{int32(le.Uint32(b)), int32(le.Uint32(b[4:])), int32(le.Uint32(b[8:])), int32(le.Uint32(b[12:])), int64(le.Uint64(b[16:]))}
	buf := uint32(call(t, in.mod, "ds_buffer"))
	for {
		n := call(t, in.mod, "ds_decode")
		if n < 0 {
			return res, errors.New(message(t, in.mod))
		}
		if n == 0 {
			break
		}
		raw, _ := mem.Read(buf, uint32(n)*uint32(res.info.channels)*4)
		for i := 0; i < len(raw); i += 4 {
			res.samples = append(res.samples, math.Float32frombits(le.Uint32(raw[i:])))
		}
	}
	res.errors = call(t, in.mod, "ds_errors")
	res.md5 = call(t, in.mod, "ds_close")
	return res, nil
}

func message(t testing.TB, m api.Module) string {
	p := uint32(call(t, m, "ds_error"))
	b, _ := m.Memory().Read(p, 128)
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

// signal makes interleaved test samples: a sine per channel plus noise.
func signal(frames, channels, bps int, seed uint64) []int32 {
	r := rand.New(rand.NewPCG(seed, 1))
	full := float64(int64(1)<<(bps-1) - 1)
	out := make([]int32, frames*channels)
	for i := range frames {
		for c := range channels {
			v := 0.6*math.Sin(2*math.Pi*float64(i)*float64(220*(c+1))/44100) + 0.1*(r.Float64()*2-1)
			out[i*channels+c] = int32(math.Round(v * full))
		}
	}
	// The extremes, to check the scaling.
	out[0], out[len(out)-1] = int32(-full-1), int32(full)
	return out
}

func check(t *testing.T, got []float32, want []int32, bps int) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%d samples, want %d", len(got), len(want))
	}
	scale := 1 / float64(int64(1)<<(bps-1))
	for i := range want {
		if exp := float32(float64(want[i]) * scale); got[i] != exp {
			t.Fatalf("sample %d: %v, want %v", i, got[i], exp)
		}
	}
}

func TestVerbatim(t *testing.T) {
	for _, c := range []struct{ channels, bps, rate, block, frames int }{
		{2, 16, 44100, 4096, 44100 * 3},
		{1, 16, 48000, 1152, 10000},
		{6, 24, 96000, 4096, 30000},
	} {
		want := signal(c.frames, c.channels, c.bps, uint64(c.channels))
		res, err := decode(t, bytes.NewReader(encodeFLAC(want, c.channels, c.bps, c.rate, c.block, true)))
		if err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		if res.info != (info{int32(c.rate), int32(c.channels), int32(c.bps), 1, int64(c.frames)}) {
			t.Errorf("info %+v", res.info)
		}
		check(t, res.samples, want, c.bps)
		if res.md5 != md5OK || res.errors != 0 {
			t.Errorf("%+v: md5 %d, errors %d", c, res.md5, res.errors)
		}
	}
}

func TestMD5(t *testing.T) {
	samples := signal(20000, 2, 16, 9)
	res, err := decode(t, bytes.NewReader(encodeFLAC(samples, 2, 16, 44100, 4096, false)))
	if err != nil || res.md5 != md5None {
		t.Errorf("without MD5: %d %v", res.md5, err)
	}
	// Same stream, but the STREAMINFO MD5 belongs to other samples.
	other := encodeFLAC(signal(20000, 2, 16, 10), 2, 16, 44100, 4096, true)
	stream := encodeFLAC(samples, 2, 16, 44100, 4096, true)
	copy(stream[8+18:8+34], other[8+18:8+34])
	res, err = decode(t, bytes.NewReader(stream))
	if err != nil || res.md5 != md5Mismatch {
		t.Errorf("wrong MD5: %d %v", res.md5, err)
	}
}

func TestDamaged(t *testing.T) {
	stream := encodeFLAC(signal(20000, 2, 16, 3), 2, 16, 44100, 4096, true)
	// A flipped byte in the second frame: a CRC error, decoding goes on.
	bad := bytes.Clone(stream)
	bad[42+4096*4+500] ^= 0x55
	res, err := decode(t, bytes.NewReader(bad))
	if err != nil || res.errors == 0 || res.md5 == md5OK {
		t.Errorf("damaged frame: errors %d, md5 %d, %v", res.errors, res.md5, err)
	}
	// Not FLAC at all, and a stream cut short.
	if _, err := decode(t, bytes.NewReader([]byte("this is not a FLAC stream at all"))); err == nil {
		t.Error("garbage was accepted")
	}
	if res, err := decode(t, bytes.NewReader(stream[:len(stream)/2])); err != nil || res.md5 == md5OK {
		t.Errorf("truncated: md5 %d, %v", res.md5, err)
	}
}

// failingReader returns data, then an error (a cancel in DeskSafe).
type failingReader struct{ r io.Reader }

func (f *failingReader) Read(b []byte) (int, error) {
	n, err := f.r.Read(b)
	if err == io.EOF || n == 0 {
		return 0, errors.New("cancelled")
	}
	return n, nil
}

func TestAbort(t *testing.T) {
	stream := encodeFLAC(signal(20000, 2, 16, 4), 2, 16, 44100, 4096, true)
	_, err := decode(t, &failingReader{bytes.NewReader(stream[:len(stream)/2])})
	if err == nil {
		t.Error("a failing read wasn't reported")
	}
}

// TestFlacTool decodes the output of the reference encoder (fixed and LPC
// subframes, Rice coding, stereo decorrelation) when the flac command is
// installed (CI), and measures the speed (SPEC-audio AS-3).
func TestFlacTool(t *testing.T) {
	flac, err := exec.LookPath("flac")
	if err != nil {
		t.Skip("flac command not installed")
	}
	dir := t.TempDir()
	for _, c := range []struct {
		channels, bps, seconds int
		level                  string
	}{{2, 16, 60, "-8"}, {2, 24, 10, "-5"}, {1, 16, 10, "-0"}} {
		want := signal(44100*c.seconds, c.channels, c.bps, 7)
		raw := new(bytes.Buffer)
		b := make([]byte, 4)
		for _, s := range want {
			binary.LittleEndian.PutUint32(b, uint32(s))
			raw.Write(b[:c.bps/8])
		}
		in, out := filepath.Join(dir, "in.raw"), filepath.Join(dir, "out.flac")
		os.WriteFile(in, raw.Bytes(), 0o644)
		cmd := exec.Command(flac, c.level, "--silent", "--force", "--force-raw-format", "--endian=little", "--sign=signed",
			"--channels="+strconv.Itoa(c.channels), "--bps="+strconv.Itoa(c.bps), "--sample-rate=44100", "-o", out, in)
		if o, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("flac: %v %s", err, o)
		}
		data, _ := os.ReadFile(out)
		start := time.Now()
		res, err := decode(t, bytes.NewReader(data))
		elapsed := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		check(t, res.samples, want, c.bps)
		if res.md5 != md5OK || res.errors != 0 {
			t.Errorf("%+v: md5 %d, errors %d", c, res.md5, res.errors)
		}
		t.Logf("flac %s, %d ch, %d bit, %d s: decoded in %v (%.0fx real time; 1 h ≈ %.1f s)", c.level, c.channels, c.bps,
			c.seconds, elapsed.Round(time.Millisecond), float64(c.seconds)/elapsed.Seconds(), 3600*elapsed.Seconds()/float64(c.seconds))
	}
}

