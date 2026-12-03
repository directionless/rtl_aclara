package frame

import (
	"reflect"
	"testing"
	"time"
)

// Tests of the 0x41 reading layout. readingMsg and encode are in
// frame_test.go.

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
