package frame

import (
	"reflect"
	"testing"
	"time"
)

// encode builds the bits of a burst from message bytes (without CRC): an
// alternating preamble, the sync word, the bytes least significant bit
// first, the CRC, and a few trailing bits. The data here is made up.
func encode(msg []byte) []byte {
	var bits []byte
	for k := 0; k < 94; k++ {
		bits = append(bits, byte(k&1))
	}
	bits = append(bits, Sync...)
	start := len(bits)
	for _, v := range msg {
		for b := 0; b < 8; b++ {
			bits = append(bits, v>>b&1)
		}
	}
	crc := CRC16(bits[start:])
	for b := 15; b >= 0; b-- {
		bits = append(bits, byte(crc>>b&1))
	}
	return append(bits, 0, 1, 1, 0, 1, 0, 0, 1)
}

// A made-up reading message: MTU ID 12345678, reading 123456.
var readingMsg = []byte{
	0x0a, 0x41, 0x20,
	0x4e, 0x61, 0xbc, 0x00, // 12345678
	0x6a, 0x12, 0x30, 0x00, // 2026-08-09 03:00
	0x3c,
	0xa5, 0x08,
	0x40, 0xe2, 0x01, // 123456
	0x21, 0x43, 0x65, 0x87, 0xa9, 0x0b,
}

func TestParseReading(t *testing.T) {
	f, ok := Parse(encode(readingMsg))
	if !ok {
		t.Fatal("no frame")
	}
	if !f.CRCOK || !f.KnownType {
		t.Errorf("CRCOK %v, KnownType %v", f.CRCOK, f.KnownType)
	}
	if f.Message != Reading || f.MTUID != 12345678 || f.Reading != 123456 || f.ReadingBits != 24 {
		t.Errorf("got %s id %d reading %d (%d bits)", f.Message, f.MTUID, f.Reading, f.ReadingBits)
	}
	if want := time.Date(2026, 8, 9, 3, 0, 0, 0, time.UTC); !f.MeterTime.Equal(want) {
		t.Errorf("reading time %v", f.MeterTime)
	}
	if f.Port != 1 {
		t.Errorf("port %d", f.Port)
	}
	if want := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}; !reflect.DeepEqual(f.Usage, want) {
		t.Errorf("usage %v", f.Usage)
	}
	if !reflect.DeepEqual(f.Bytes, readingMsg) {
		t.Errorf("bytes %x", f.Bytes)
	}
}

// A made-up second-port message with a 16-bit reading and, instead of a
// date, a count of seconds since the reading: 0x1832 = 6194.
func TestParseSecondPort(t *testing.T) {
	msg := []byte{
		0x0a, 0x41, 0x18,
		0x4e, 0x61, 0xbc, 0x00,
		0x00, 0x00, 0x32, 0x18, // 6194 s
		0x3c,
		0xa5, 0x44,
		0xd2, 0x04, // 1234
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	}
	f, ok := Parse(encode(msg))
	if !ok || !f.CRCOK || !f.KnownType || f.Message != Reading {
		t.Fatalf("ok %v, frame %+v", ok, f)
	}
	if f.Port != 2 || f.Reading != 1234 || f.ReadingBits != 16 || !f.MeterTime.IsZero() {
		t.Errorf("port %d, reading %d (%d bits), time %v", f.Port, f.Reading, f.ReadingBits, f.MeterTime)
	}
	if !f.HasMeterAge || f.MeterAge != 6194*time.Second {
		t.Errorf("age %v (has %v)", f.MeterAge, f.HasMeterAge)
	}
}

// A message with a date has no count of seconds.
func TestDatedHasNoAge(t *testing.T) {
	if f, _ := Parse(encode(readingMsg)); f.HasMeterAge {
		t.Errorf("age %v on a dated message", f.MeterAge)
	}
}

// The longest reading message seen carries a 32-bit reading.
func TestParseThirtyTwoBit(t *testing.T) {
	msg := []byte{
		0x0a, 0x41, 0x28,
		0x4e, 0x61, 0xbc, 0x00,
		0x6a, 0x12, 0x30, 0x00, 0x3c,
		0xa5, 0x4c,
		0x15, 0xcd, 0x5b, 0x07, // 123456789
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	}
	f, ok := Parse(encode(msg))
	if !ok || !f.CRCOK || !f.KnownType || f.Message != Reading {
		t.Fatalf("ok %v, frame %+v", ok, f)
	}
	if f.Port != 2 || f.Reading != 123456789 || f.ReadingBits != 32 {
		t.Errorf("port %d, reading %d (%d bits)", f.Port, f.Reading, f.ReadingBits)
	}
}

// A 0x41 message whose byte 13 doesn't describe a reading is not decoded as
// one, whatever its length. This one is shaped like the only such message
// seen: byte 2 0x48, byte 13 0x11, a payload of ones.
func TestNotAReading(t *testing.T) {
	msg := []byte{
		0x0a, 0x41, 0x48,
		0x4e, 0x61, 0xbc, 0x00,
		0x6a, 0x12, 0x30, 0x00, 0x3c,
		0xa5, 0x11,
		0xbf, 0x7f, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
	}
	f, ok := Parse(encode(msg))
	if !ok || !f.CRCOK || f.MTUID != 12345678 {
		t.Fatalf("ok %v, frame %+v", ok, f)
	}
	if f.Message != Unknown || f.KnownType || f.Reading != 0 || f.Usage != nil {
		t.Errorf("message %s, known %v, reading %d, usage %v", f.Message, f.KnownType, f.Reading, f.Usage)
	}
	// The same with a reading's length but byte 13 saying two bytes.
	bad := append([]byte{}, readingMsg...)
	bad[13] = 0x04
	if f, _ := Parse(encode(bad)); f.Message != Unknown {
		t.Errorf("width mismatch decoded as %s", f.Message)
	}
}

// The shortest reading message carries an 8-bit reading.
func TestParseEightBit(t *testing.T) {
	msg := []byte{
		0x0a, 0x41, 0x10,
		0x4e, 0x61, 0xbc, 0x00,
		0x6a, 0x12, 0x30, 0x00, 0x3c,
		0xa5, 0x40,
		0x07,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	}
	f, ok := Parse(encode(msg))
	if !ok || !f.CRCOK || !f.KnownType || f.Message != Reading {
		t.Fatalf("ok %v, frame %+v", ok, f)
	}
	if f.Port != 2 || f.Reading != 7 || f.ReadingBits != 8 || len(f.Usage) != 11 {
		t.Errorf("port %d, reading %d (%d bits), usage %v", f.Port, f.Reading, f.ReadingBits, f.Usage)
	}
}

func TestMeterTime(t *testing.T) {
	for _, c := range []struct {
		b    [4]byte
		want time.Time
	}{
		{[4]byte{0x6a, 0x12, 0x30, 0x00}, time.Date(2026, 8, 9, 3, 0, 0, 0, time.UTC)},
		{[4]byte{0x6a, 0x13, 0x70, 0x00}, time.Date(2026, 8, 9, 23, 0, 0, 0, time.UTC)},
		{[4]byte{0x6a, 0x13, 0x80, 0x00}, time.Time{}}, // hour 24
		{[4]byte{0x00, 0x00, 0x32, 0x18}, time.Time{}}, // no month or day
		{[4]byte{0x6a, 0x12, 0x30, 0x01}, time.Time{}}, // low bits set
		{[4]byte{0x68, 0xbe, 0x30, 0x00}, time.Time{}}, // 31 February
	} {
		if got := meterTime(c.b[:]); !got.Equal(c.want) {
			t.Errorf("% x: got %v, want %v", c.b, got, c.want)
		}
	}
}

func TestParseShort(t *testing.T) {
	msg := []byte{0x0a, 0x21, 0x40, 0x4e, 0x61, 0xbc, 0x00, 0x68, 0xe6, 0x70, 0x00}
	f, ok := Parse(encode(msg))
	if !ok || !f.CRCOK || f.Message != Short || f.MTUID != 12345678 {
		t.Errorf("ok %v, frame %+v", ok, f)
	}
}

func TestBadCRC(t *testing.T) {
	bits := encode(readingMsg)
	bits[94+16+50] ^= 1
	f, ok := Parse(bits)
	if !ok || f.CRCOK {
		t.Errorf("ok %v, CRCOK %v", ok, f.CRCOK)
	}
}

func TestNoSync(t *testing.T) {
	if _, ok := Parse(make([]byte, 400)); ok {
		t.Error("found a frame in zeros")
	}
}
