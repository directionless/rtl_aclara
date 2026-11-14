// Package frame turns the bits of an Aclara STAR MTU burst into a message.
//
// It knows nothing about radios or samples: bits in, fields out. The layout
// is described in docs/problem-statement.md. Fields marked "inferred" there
// are inferred here too.
package frame

import (
	"encoding/hex"
	"time"
)

// Sync is the 16-bit word that follows the alternating preamble, in the
// order sent.
var Sync = []byte{1, 1, 0, 1, 0, 0, 1, 0, 1, 0, 1, 1, 0, 1, 0, 0}

// preambleBits is how many alternating bits must come right before the sync
// word for it to count.
const preambleBits = 32

// Message kinds.
const (
	Reading = "reading" // byte 1 is 0x41; sent on F1
	Short   = "short"   // byte 1 is 0x21; sent on F2, 60 s after the reading
	Unknown = "unknown"
)

// lengths maps (byte 1, byte 2) to the message length in bytes after the
// sync word, CRC included. On reading messages it has always been 21 plus
// byte 2 divided by 8.
var lengths = map[[2]byte]int{
	{0x41, 0x28}: 26, // 32-bit reading
	{0x41, 0x20}: 25, // 24-bit reading
	{0x41, 0x18}: 24, // 16-bit reading
	{0x41, 0x10}: 23, // 8-bit reading
	{0x21, 0x40}: 13,
}

// Frame is one decoded message.
type Frame struct {
	// Bytes are the message bytes after the sync word, each one reflected
	// (the meter sends the least significant bit first), without the CRC.
	Bytes []byte
	// KnownType says the message length came from the table, not from
	// trying lengths until the CRC fitted.
	KnownType bool
	CRCOK     bool
	MTUID     uint32
	Message   string

	// The rest is set on reading messages only.

	Reading     uint64
	ReadingBits int
	// Port is 1 or 2. An MTU with two registers sends the second one's
	// reading 60 s after the first, with bit 6 of byte 13 set (inferred).
	Port int
	// MeterTime is the date and hour the meter put in the message, by its
	// own clock, which looks like UTC but is hours off on some meters. We
	// take it to be when the reading was taken. It is the zero time when
	// the message carries no date (inferred).
	MeterTime time.Time
	// MeterAge is how long ago the reading was taken, as counted by the
	// meter in seconds. MTUs that send no date send this instead; HasMeterAge
	// says whether this message did (inferred).
	MeterAge    time.Duration
	HasMeterAge bool
	// Usage is what the register counted in each of the eleven hours up to
	// MeterTime, newest first (inferred).
	Usage []int
	// Flags are bytes 0, 12 and 13. Byte 13 holds the port and the reading
	// width; the rest is unknown.
	Flags [3]byte
}

// Hex returns Bytes as a hex string.
func (f Frame) Hex() string { return hex.EncodeToString(f.Bytes) }

// CRC16 is CRC-16 with polynomial 0x1021 and initial value 0xFFFF, over bits
// in the order sent. Over a message with its CRC appended it gives 0.
func CRC16(bits []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, b := range bits {
		top := (crc>>15)&1 ^ uint16(b&1)
		crc <<= 1
		if top != 0 {
			crc ^= 0x1021
		}
	}
	return crc
}

// FindSync returns the index of the first bit after the sync word, or -1.
// Bits are 0 or 1, in the order sent, with 1 the higher frequency.
func FindSync(bits []byte) int {
	// The sync word right after the preamble.
	if i := findAfterPreamble(bits, Sync, 0); i >= 0 {
		return i
	}
	// The same with the preamble in the other phase, where the sync word's
	// first bit runs into the preamble's last.
	return findAfterPreamble(bits, Sync[1:], 1)
}

// findAfterPreamble looks for word preceded by preambleBits alternating bits
// that start with the given bit value.
func findAfterPreamble(bits, word []byte, first byte) int {
	for i := preambleBits; i+len(word) <= len(bits); i++ {
		if !equal(bits[i:i+len(word)], word) {
			continue
		}
		ok := true
		for k := 0; k < preambleBits; k++ {
			if bits[i-preambleBits+k] != first^byte(k&1) {
				ok = false
				break
			}
		}
		if ok {
			return i + len(word)
		}
	}
	return -1
}

func equal(a, b []byte) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Parse finds the sync word in a burst's bits and decodes what follows.
// It returns false when there is no sync word or too little after it.
func Parse(bits []byte) (Frame, bool) {
	i := FindSync(bits)
	if i < 0 {
		return Frame{}, false
	}
	return Decode(bits[i:])
}

// Decode decodes the bits that follow the sync word. Extra bits after the
// message are ignored. It returns false when there are fewer than 9 bytes.
func Decode(body []byte) (Frame, bool) {
	raw := make([]byte, 0, len(body)/8)
	for k := 0; k+8 <= len(body); k += 8 {
		var v byte
		for b := 0; b < 8; b++ {
			v |= (body[k+b] & 1) << b
		}
		raw = append(raw, v)
	}
	if len(raw) < 9 {
		return Frame{}, false
	}

	var f Frame
	n, known := lengths[[2]byte{raw[1], raw[2]}]
	f.KnownType = known
	if !known {
		// Unknown message type: take the first length whose CRC fits.
		n = len(raw)
		for k := 9; k <= len(raw); k++ {
			if CRC16(body[:8*k]) == 0 {
				n = k
				break
			}
		}
	}
	f.CRCOK = len(raw) >= n && CRC16(body[:8*n]) == 0
	by := raw[:min(n-2, len(raw))]
	f.Bytes = by
	f.MTUID = uint32(by[3]) | uint32(by[4])<<8 | uint32(by[5])<<16 | uint32(by[6])<<24
	f.Message = Unknown

	switch {
	case by[1] == 0x41 && readingWidth(by) > 0:
		f.Message = Reading
		width := readingWidth(by)
		for k := width - 1; k >= 0; k-- {
			f.Reading = f.Reading<<8 | uint64(by[14+k])
		}
		f.ReadingBits = 8 * width
		f.Port = 1 + int(by[13]>>6&1)
		f.MeterTime = meterTime(by[7:11])
		if f.MeterTime.IsZero() && by[7] == 0 && by[8] == 0 {
			f.MeterAge = time.Duration(uint16(by[9])|uint16(by[10])<<8) * time.Second
			f.HasMeterAge = true
		}
		for _, b := range by[len(by)-6:] {
			f.Usage = append(f.Usage, int(b&15), int(b>>4))
		}
		// The twelfth nibble has been zero in every message seen, also
		// where a non-zero value would have shifted into it.
		f.Usage = f.Usage[:11]
		f.Flags = [3]byte{by[0], by[12], by[13]}
	case by[1] == 0x21:
		f.Message = Short
	}
	return f, true
}

// readingWidth returns how many bytes of reading a 0x41 message carries, or
// 0 when it isn't laid out as a reading. Byte 13 gives the width, less one,
// in bits 2 and 3, and it has to fit the message's length. Bit 6 is the
// port. A message with other bits set there has been seen once, with a
// payload of nearly all ones; that is not a reading.
func readingWidth(by []byte) int {
	if len(by) < 21 || by[13]&0xb3 != 0 {
		return 0
	}
	width := int(by[13]>>2&3) + 1
	if width != len(by)-20 {
		return 0
	}
	return width
}

// meterTime unpacks bytes 7 to 10, read as one big-endian number: six bits
// of year (from 2000), four of month, five of day, five of hour, and twelve
// that are zero. It returns the zero time for anything that isn't a date on
// the hour. Some MTUs send something else there.
func meterTime(b []byte) time.Time {
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	year, month := 2000+int(v>>26), time.Month(v>>22&15)
	day, hour := int(v>>17&31), int(v>>12&31)
	if v&0xfff != 0 || month < 1 || month > 12 || day < 1 || hour > 23 {
		return time.Time{}
	}
	t := time.Date(year, month, day, hour, 0, 0, 0, time.UTC)
	if t.Day() != day { // 31 June and the like
		return time.Time{}
	}
	return t
}
