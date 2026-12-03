package frame

// decode41 fills in a 0x41 reading message, laid out as the package comment
// describes. The layout was worked out from 3321-012-DBW MTUs (FCC ID
// LLB09010B1W) on one utility's meters. It leaves f as it is when byte 13 doesn't describe a reading
// that fits the message's length.
func (f *Frame) decode41(by []byte) {
	width := readingWidth(by)
	if width == 0 {
		return
	}
	f.Message = Reading
	for k := width - 1; k >= 0; k-- {
		f.Reading = f.Reading<<8 | uint64(by[14+k])
	}
	f.ReadingBits = 8 * width
	f.Port = 1 + int(by[13]>>6&1)
	f.setMeterTime(by)
	for _, b := range by[len(by)-6:] {
		f.Usage = append(f.Usage, int(b&15), int(b>>4))
	}
	// The twelfth nibble has been zero in every message seen, also where a
	// non-zero value would have shifted into it.
	f.Usage = f.Usage[:11]
	f.Flags = [3]byte{by[0], by[12], by[13]}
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
