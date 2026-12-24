// Package wazero checks the built module (out/libflac.wasm) end to end with
// wazero: it decodes FLAC streams and compares the samples with the ones
// that were encoded, so a broken build, patch or toolchain update shows up
// as a mismatch. FLAC is lossless: every correct decoder returns exactly
// the encoded samples.
//
// Run after build/build.sh:  cd test/wazero && go test ./...
package wazero

import (
	"bytes"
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
)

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
