package test

import (
	"crypto/md5"
	"encoding/binary"
)

// A minimal FLAC writer for the tests: VERBATIM subframes only, so the
// samples a decoder must return are exactly the ones written. Real encoder
// output (fixed and LPC subframes, Rice coding) is covered by the test with
// the flac command (TestFlacTool).

type bitWriter struct {
	buf  []byte
	acc  uint64
	nacc uint
}

func (w *bitWriter) bits(v uint64, n uint) {
	for i := int(n) - 1; i >= 0; i-- {
		w.acc = w.acc<<1 | (v>>uint(i))&1
		w.nacc++
		if w.nacc == 8 {
			w.buf = append(w.buf, byte(w.acc))
			w.acc, w.nacc = 0, 0
		}
	}
}

func (w *bitWriter) align() {
	if w.nacc > 0 {
		w.bits(0, 8-w.nacc)
	}
}

func crc8(b []byte) byte {
	var c byte
	for _, x := range b {
		c ^= x
		for range 8 {
			if c&0x80 != 0 {
				c = c<<1 ^ 0x07
			} else {
				c <<= 1
			}
		}
	}
	return c
}

func crc16(b []byte) uint16 {
	var c uint16
	for _, x := range b {
		c ^= uint16(x) << 8
		for range 8 {
			if c&0x8000 != 0 {
				c = c<<1 ^ 0x8005
			} else {
				c <<= 1
			}
		}
	}
	return c
}

// utf8Num codes a frame number as FLAC does (UTF-8 style, up to 36 bits).
func utf8Num(n uint64) []byte {
	if n < 0x80 {
		return []byte{byte(n)}
	}
	k := 1 // continuation bytes; the lead byte keeps 6-k bits
	for n >= 1<<uint(5*k+6) {
		k++
	}
	out := []byte{byte(0xFF<<uint(7-k)) | byte(n>>uint(6*k))}
	for i := k - 1; i >= 0; i-- {
		out = append(out, 0x80|byte(n>>uint(6*i))&0x3F)
	}
	return out
}

// encodeFLAC writes interleaved samples (channels, bps 16 or 24) as FLAC
// with blocks of blockSize; md5 false leaves the STREAMINFO MD5 zero.
func encodeFLAC(samples []int32, channels, bps, rate, blockSize int, md5sum bool) []byte {
	frames := len(samples) / channels
	var sum [16]byte
	if md5sum {
		h := md5.New()
		b := make([]byte, 4)
		for _, s := range samples {
			binary.LittleEndian.PutUint32(b, uint32(s))
			h.Write(b[:bps/8])
		}
		copy(sum[:], h.Sum(nil))
	}
	si := &bitWriter{}
	si.bits(uint64(blockSize), 16)
	si.bits(uint64(blockSize), 16)
	si.bits(0, 24)
	si.bits(0, 24)
	si.bits(uint64(rate), 20)
	si.bits(uint64(channels-1), 3)
	si.bits(uint64(bps-1), 5)
	si.bits(uint64(frames), 36)
	out := []byte("fLaC")
	out = append(out, 0x80, 0, 0, 34) // last block: STREAMINFO
	out = append(out, si.buf...)
	out = append(out, sum[:]...)
	for f, start := uint64(0), 0; start < frames; f, start = f+1, start+blockSize {
		n := min(blockSize, frames-start)
		w := &bitWriter{}
		w.bits(0xFFF8, 16)                // sync, fixed block size
		w.bits(0x7, 4)                    // block size: 16 bits at the end of the header
		w.bits(0, 4)                      // sample rate from STREAMINFO
		w.bits(uint64(channels-1), 4)     // independent channels
		w.bits(0, 3)                      // bits per sample from STREAMINFO
		w.bits(0, 1)
		w.buf = append(w.buf, utf8Num(f)...)
		w.bits(uint64(n-1), 16)
		w.buf = append(w.buf, crc8(w.buf))
		for c := range channels {
			w.bits(0x02, 8) // VERBATIM, no wasted bits
			for i := range n {
				w.bits(uint64(uint32(samples[(start+i)*channels+c]))&(1<<bps-1), uint(bps))
			}
		}
		w.align()
		crc := crc16(w.buf)
		w.buf = append(w.buf, byte(crc>>8), byte(crc))
		out = append(out, w.buf...)
	}
	return out
}
