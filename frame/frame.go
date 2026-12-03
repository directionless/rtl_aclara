// Package frame turns the bits of an Aclara STAR MTU burst into a message.
//
// It knows nothing about radios or samples: bits in, fields out.
//
// None of this comes from a specification. It was worked out from about
// 225 messages from 67 meters. "Verified" below means it held on every
// message with a good CRC, or was checked against a meter's label and dial.
// "Inferred" means it fits everything seen and is explained after the
// tables. "Unknown" means just that.
//
// # On the air
//
// A burst is about 5 ms of bare carrier, about 94 alternating bits of
// preamble, the 16-bit sync word 1101001010110100, the message, and 28 more
// bits of unknown purpose. Every byte of the message is sent least
// significant bit first; this package turns each one round, and the offsets
// below count those bytes from the first after the sync word.
//
// The message ends in a CRC-16: polynomial 0x1021, initial value 0xFFFF, no
// final XOR, computed over the message's bits in the order they were sent
// (before turning the bytes round), and sent most significant bit first.
// Run over message and CRC together it gives zero. (Verified.)
//
// # Every message
//
//	0     0x0a, sometimes 0x2a                               unknown
//	1     0x41 reading message, 0x21 short message           verified
//	2     goes with the length, see below                    verified
//	3-6   MTU ID, little-endian, as printed on the label     verified
//
// A reading message is 21 bytes plus byte 2 divided by 8, CRC included:
// 23, 24, 25 or 26 bytes for byte 2 of 0x10, 0x18, 0x20 or 0x28. The short
// message has 0x40 there and is 13 bytes.
//
// # Reading message (0x41), sent on the label's F1 frequency
//
//	7-10  the meter's date and hour, or a count of seconds   inferred
//	11    0x3c on most meters, 0x97 on a few, 0x00 once      unknown
//	12    0xa0 to 0xbd, changing from message to message     unknown
//	13    bit 6: port; bits 2-3: reading bytes minus one     inferred
//	14..  the reading, little-endian, 1 to 4 bytes           verified
//	last 6 bytes before the CRC: eleven usage values         inferred
//
// Bytes 7-10, read as one big-endian number, hold six bits of year (from
// 2000), four of month, five of day, five of hour and twelve zero bits.
// The clock looks like UTC. A few MTUs have zeros in bytes 7-8 instead, and
// in bytes 9-10 a little-endian count of seconds since the reading was
// taken.
//
// Byte 13: an MTU with two registers sends two messages 60 s apart, the
// second with bit 6 set. With any of bits 0, 1, 4, 5 or 7 set (seen once,
// 0x11) the message is not a reading, and is reported as unknown.
//
// The usage values are four bits each, newest first, the low half of each
// byte before the high half. The twelfth half-byte is always zero. Each
// value is what the register counted in one hour, the newest hour ending at
// the meter's date and hour.
//
// # Why the inferred fields are believed
//
// A meter takes a reading every six hours and sends it once, at what looks
// like a random time in the six hours after. In all 131 pairs of
// consecutive messages from one register, the date stepped six hours, the
// usage list shifted six places, and the reading rose by exactly the sum of
// the six new values. Messages were heard zero to six hours after their
// date in 180 of 189 cases.
//
// The exceptions are meters whose clocks are wrong. Seven messages from
// five meters were heard before their own date, by up to three hours; a
// fixed error per meter explains each. So the date is the meter's opinion.
//
// The count of seconds was checked on two MTUs heard three times each: the
// time heard less the count gave times six hours apart to the second.
//
// Meters with 0x97 in byte 11 were heard up to 16 hours after their date
// and have usage values up to 15. What their values cover is unknown, so
// Hours leaves them alone.
//
// # Reading message (0x49), sent on the label's F1 frequency
//
// Seen from Aclara 3451-103-XBW "RF 3400" MTUs (FCC ID LLB2019006, hardware
// L, firmware 01.06) on City of Austin Water meters, on F1 457.0375 MHz.
// Every message heard from that deployment is 0x49 or a relative; none is
// 0x41, so the two layouts appear to be different generations rather than
// variants of one.
//
//	7-10  the meter's date and hour, as on 0x41                verified
//	11    0x3c                                                 unknown
//	12    high nibble 0x10 on a reading; low three bits are    verified
//	      the top of the usage width map
//	13    the low eight bits of the usage width map            verified
//	14-17 the register, little-endian, 32 bits, in             verified
//	      HUNDREDTHS OF A GALLON
//	18..  eleven hourly usage values, newest first, also in    verified
//	      hundredths of a gallon
//
// Byte 13 is NOT the 0x41 port-and-width byte. On 0x49 it is the width map
// described at usage49, and applying the 0x41 rule for it ("bits 0, 1, 4, 5
// or 7 set means this is not a reading") rejects ordinary messages: those
// bits are set whenever the corresponding hour needs the wider form.
//
// Each usage value is three nibbles, or five where its width bit is set, so
// the message grows by one byte for every two wide hours. That is the whole
// of the length variation: 21 + byte 2 / 8 still gives the length.
//
// # Why the 0x49 fields are believed
//
// Across 183 messages from 50 MTUs in one neighbourhood, the length rule
// held on every message. For consecutive messages from one MTU whose dates
// were N hours apart, the N newest usage values summed to the difference of
// the two registers, as exact integer equality, in 88 of 88 pairs from 33
// MTUs. Decoding the same fields as fixed three-nibble runs gives 59 of 88.
//
// The unit and the register offset were checked against a meter's own
// mechanical dial and against the hourly consumption the utility publishes
// for that account: every hour of every message checked agreed with the
// utility to within its published rounding of 0.1 gal, including hours of
// 46.8 and 126.7 gal that do not fit a three-nibble field at all.
//
// What picks the wide form is not established. In the 88 verified pairs
// every value of 2048 or more is wide and none below it is, and wide values
// run from 2057 to 82115, but that threshold is an observation, not a rule
// taken from the meter.
//
// # Short message (0x21), sent on F2 60 s after the reading message
//
//	7-10  e.g. 68 e6 70 00; the first byte rises by about    unknown
//	      one per 256 s across meters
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
		if uint64(u) > reading {
			break
		}
		reading -= uint64(u)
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
	n, known := lengths[[2]byte{raw[1], raw[2]}]
	if !known && raw[1] == 0x49 {
		// 0x49 carries a variable number of wide usage fields, so its
		// length cannot be tabulated by byte 2 alone; the 21 + byte 2 / 8
		// rule gives it directly.
		n, known = 21+int(raw[2])/8, true
	}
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
	case by[1] == 0x49 && len(by) >= 21 && by[12]&0xf0 == 0x10:
		f.Message = Reading
		f.Reading = uint64(by[14]) | uint64(by[15])<<8 |
			uint64(by[16])<<16 | uint64(by[17])<<24
		f.ReadingBits = 32
		// Byte 13 is the usage width map on 0x49, so it does not carry
		// the port here. Whether 0x49 MTUs can have two registers, and
		// where that would be flagged, is not established.
		f.Port = 1
		f.MeterTime = meterTime(by[7:11])
		if f.MeterTime.IsZero() && by[7] == 0 && by[8] == 0 {
			f.MeterAge = time.Duration(uint16(by[9])|uint16(by[10])<<8) * time.Second
			f.HasMeterAge = true
		}
		f.Usage = usage49(by)
		f.Flags = [3]byte{by[0], by[12], by[13]}
	case by[1] == 0x21:
		f.Message = Short
	}
	return f, true
}

// usage49 decodes the eleven hourly values of a 0x49 message, newest first,
// or nil when the message is too short to hold them.
//
// Each value is a run of nibbles in the order sent, least significant nibble
// first. The run is three nibbles wide normally and five when the matching
// bit of the width map is set, so a message grows by two nibbles for every
// hour that needs the wider form.
//
// The width map is eleven bits: for value k, counting the newest as zero,
// bit 10-k. Bits 0 to 7 are byte 13; bits 8, 9 and 10 are bits 0, 1 and 2 of
// byte 12.
func usage49(by []byte) []int {
	if len(by) < 19 {
		return nil
	}
	nib := make([]int, 0, 2*(len(by)-18))
	for _, b := range by[18:] {
		nib = append(nib, int(b>>4), int(b&15))
	}
	out := make([]int, 0, 11)
	for k, i := 0, 0; k < 11; k++ {
		p := 10 - k
		wide := false
		if p < 8 {
			wide = by[13]>>uint(p)&1 == 1
		} else {
			wide = by[12]>>uint(p-8)&1 == 1
		}
		w := 3
		if wide {
			w = 5
		}
		if i+w > len(nib) {
			return nil
		}
		v := 0
		for j := 0; j < w; j++ {
			v |= nib[i+j] << (4 * j)
		}
		out = append(out, v)
		i += w
	}
	return out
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
