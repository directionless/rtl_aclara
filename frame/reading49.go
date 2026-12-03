package frame

// decode49 fills in a 0x49 reading message, laid out as the package comment
// describes. The layout was worked out from 3451-103-XBW "RF 3400" MTUs (FCC
// ID LLB2019006) on City of Austin Water meters. It leaves f as it is when the message is too short or byte 12
// doesn't mark it as a reading.
func (f *Frame) decode49(by []byte) {
	if len(by) < 21 || by[12]&0xf0 != 0x10 {
		return
	}
	f.Message = Reading
	f.Reading = uint64(by[14]) | uint64(by[15])<<8 |
		uint64(by[16])<<16 | uint64(by[17])<<24
	f.ReadingBits = 32
	// Byte 13 is the usage width map on 0x49, so it does not carry the
	// port here. Whether 0x49 MTUs can have two registers, and where that
	// would be flagged, is not established.
	f.Port = 1
	f.setMeterTime(by)
	f.Usage = usage49(by)
	f.Flags = [3]byte{by[0], by[12], by[13]}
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
	widthMap := uint(by[12]&7)<<8 | uint(by[13])
	nib := make([]int, 0, 2*(len(by)-18))
	for _, b := range by[18:] {
		nib = append(nib, int(b>>4), int(b&15))
	}
	out := make([]int, 0, 11)
	for k, i := 0, 0; k < 11; k++ {
		w := 3
		if widthMap>>(10-k)&1 == 1 {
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
