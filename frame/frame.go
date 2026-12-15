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
	Reading = "reading" // byte 1 is 0x41 or 0x49; sent on F1
	Short   = "short"   // byte 1 is 0x21; sent on F2, 60 s after the reading
	Unknown = "unknown"
)

// Message types, byte 1 of every message. Each is known from one deployment
// of one MTU model; see "Which MTUs send which layout" in the package
// comment before trusting one on another model.
const (
	type41 = 0x41 // reading message, see reading41.go
	type49 = 0x49 // reading message, see reading49.go
	type21 = 0x21 // short message
)

// lengths maps (byte 1, byte 2) to the message length in bytes after the
// sync word, CRC included, for the types whose byte 2 takes only a few
// values. On reading messages it has always been 21 plus byte 2 divided by 8.
var lengths = map[[2]byte]int{
	{type41, 0x28}: 26, // 32-bit reading
	{type41, 0x20}: 25, // 24-bit reading
	{type41, 0x18}: 24, // 16-bit reading
	{type41, 0x10}: 23, // 8-bit reading
	{type21, 0x40}: 13,
}

// messageLength returns the length in bytes after the sync word, CRC
// included, of a message whose bytes 1 and 2 are given, or false when the
// type is not one we know.
func messageLength(b1, b2 byte) (int, bool) {
	if b1 == type49 {
		// 0x49 carries a variable number of wide usage fields, so its
		// length cannot be tabulated by byte 2; the 21 + byte 2 / 8 rule
		// gives it directly.
		return 21 + int(b2)/8, true
	}
	n, ok := lengths[[2]byte{b1, b2}]
	return n, ok
}

// Frame is one decoded message.
type Frame struct {
	// Bytes are the message bytes after the sync word, each one reflected
	// (the meter sends the least significant bit first), without the CRC.
	Bytes []byte
	// KnownType says the message length came from what we know of its
	// type, not from trying lengths until the CRC fitted.
	KnownType bool
	CRCOK     bool
	MTUID     uint32
	Message   string

	// The rest is set on reading messages only.

	// Reading is the register's count, in the register's unit: cubic feet
	// on the 0x41 meters seen, hundredths of a gallon on 0x49.
	Reading     uint64
	ReadingBits int
	// Port is 1 or 2. An MTU with two registers sends the second one's
	// reading 60 s after the first, with bit 6 of byte 13 set (inferred, on
	// 0x41). It is always 1 on 0x49, where no port flag is known.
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
	// MeterTime, newest first, in the same unit as Reading (inferred). On
	// 0x41 each value is four bits; on 0x49, twelve or twenty.
	Usage []int
	// Flags are bytes 0, 12 and 13. On 0x41 byte 13 holds the port and the
	// reading width; on 0x49 bytes 12 and 13 hold the usage width map. The
	// rest is unknown.
	Flags [3]byte
}

// Hour is one hour of a register's history, worked out from a reading
// message.
type Hour struct {
	End     time.Time // when the hour ended
	Usage   int       // what the register counted during it
	Reading uint64    // the register's count at End
}

// ReadingTime returns when the reading was taken, by the meter's account:
// MeterTime if the message has one, and otherwise heard less MeterAge, to
// the second. It returns false when the message gives neither, or gives
// only an age and heard is the zero time.
func (f Frame) ReadingTime(heard time.Time) (time.Time, bool) {
	switch {
	case !f.MeterTime.IsZero():
		return f.MeterTime, true
	case f.HasMeterAge && !heard.IsZero():
		return heard.Add(-f.MeterAge).UTC().Truncate(time.Second), true
	}
	return time.Time{}, false
}

// Hours spreads a reading message over the eleven hours before the reading,
// oldest first. end is when the reading was taken (see ReadingTime). The
// last Hour is the reading itself; each one before it has the reading less
// the usage counted since.
//
// It returns nil for anything but a reading message with 0x3c in byte 11.
// Those are the only ones whose usage values we have checked to be hourly.
// It stops short of eleven if the usage adds up to more than the reading,
// as it would on a register that had just rolled over.
func (f Frame) Hours(end time.Time) []Hour {
	if f.Message != Reading || len(f.Bytes) < 12 || f.Bytes[11] != 0x3c {
		return nil
	}
	hours := make([]Hour, 0, len(f.Usage))
	reading := f.Reading
	for k, u := range f.Usage {
		hours = append(hours, Hour{End: end.Add(-time.Duration(k) * time.Hour), Usage: u, Reading: reading})
		used := uint64(u) //nolint:gosec // usage is decoded from unsigned bit fields, never negative
		if used > reading {
			break
		}
		reading -= used
	}
	for i, j := 0, len(hours)-1; i < j; i, j = i+1, j-1 {
		hours[i], hours[j] = hours[j], hours[i]
	}
	return hours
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
	n, known := messageLength(raw[1], raw[2])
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

	switch by[1] {
	case type41:
		f.decode41(by)
	case type49:
		f.decode49(by)
	case type21:
		f.Message = Short
	}
	return f, true
}

// setMeterTime sets MeterTime from bytes 7 to 10 of a reading message, or,
// when they hold no date and bytes 7 and 8 are zero, MeterAge from bytes 9
// and 10, a little-endian count of seconds.
func (f *Frame) setMeterTime(by []byte) {
	f.MeterTime = meterTime(by[7:11])
	if f.MeterTime.IsZero() && by[7] == 0 && by[8] == 0 {
		f.MeterAge = time.Duration(uint16(by[9])|uint16(by[10])<<8) * time.Second
		f.HasMeterAge = true
	}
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
