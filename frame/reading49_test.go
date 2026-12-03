package frame

import (
	"encoding/hex"
	"reflect"
	"testing"
	"time"
)

// build49 lays out a 0x49 message body carrying the given eleven hourly
// values, using the wide form for exactly those the meter would.
func build49(t *testing.T, vals []int, wide []bool) []byte {
	t.Helper()
	by := make([]byte, 18)
	by[1] = 0x49
	by[12] = 0x10
	for k := 0; k < 11; k++ {
		if !wide[k] {
			continue
		}
		if p := 10 - k; p < 8 {
			by[13] |= 1 << uint(p)
		} else {
			by[12] |= 1 << uint(p-8)
		}
	}
	var nib []int
	for k, v := range vals {
		w := 3
		if wide[k] {
			w = 5
		}
		for j := 0; j < w; j++ {
			nib = append(nib, v>>(4*j)&15)
		}
	}
	if len(nib)%2 == 1 {
		nib = append(nib, 0)
	}
	for i := 0; i < len(nib); i += 2 {
		by = append(by, byte(nib[i]<<4|nib[i+1]))
	}
	return by
}

func TestUsage49(t *testing.T) {
	narrow := make([]bool, 11)
	for _, tc := range []struct {
		name string
		vals []int
		wide []bool
	}{
		{"all narrow", []int{278, 163, 0, 0, 0, 214, 160, 154, 502, 332, 167}, narrow},
		{"one wide", []int{160, 154, 502, 332, 167, 312, 602, 5180, 327, 569, 155},
			[]bool{false, false, false, false, false, false, false, true, false, false, false}},
		{"wide at the oldest and newest ends",
			[]int{82115, 656, 253, 0, 1, 7092, 12670, 206, 48, 3567, 2760},
			[]bool{true, false, false, false, false, true, true, false, false, true, true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := usage49(build49(t, tc.vals, tc.wide))
			if !reflect.DeepEqual(got, tc.vals) {
				t.Errorf("usage49 = %v, want %v", got, tc.vals)
			}
		})
	}
}

// TestUsage49Golden pins the nibble order against a hand-laid-out body, so a
// change to the encoding is caught even if build49 changes with it.
func TestUsage49Golden(t *testing.T) {
	// Two values: 5180 wide (k=0, so width bit 10 -> byte 12 bit 2), then
	// 327 narrow. 5180 = 0x143c -> nibbles c,3,4,1,0; 327 = 0x147 -> 7,4,1.
	by := make([]byte, 18)
	by[1], by[12] = 0x49, 0x10|1<<2
	by = append(by, 0xc3, 0x41, 0x07, 0x41)
	by = append(by, make([]byte, 16)...) // room for the remaining nine values
	got := usage49(by)
	if len(got) != 11 || got[0] != 5180 || got[1] != 327 {
		t.Fatalf("usage49 = %v, want first two 5180, 327", got)
	}
}

func TestUsage49Short(t *testing.T) {
	for _, h := range []string{"", "0a49", "0a49810f703b046afcd0003c1000"} {
		by, _ := hex.DecodeString(h)
		if got := usage49(by); got != nil {
			t.Errorf("usage49(%q) = %v, want nil", h, got)
		}
	}
}

// captured49 is three 0x49 messages received from one City of Austin water
// MTU on 2026-11-30, six hours apart, as the bytes after the sync word
// without the CRC. The meter identifier in bytes 3 to 6 has been replaced
// with the same made-up 12345678 the other tests use; encode recomputes the
// CRC over the changed bytes. Nothing else has been touched.
//
// Byte 2 is 0x89, 0xa1 and 0xa1: the first message carries one hour in the
// wide form and the other two carry four, which is the whole reason the
// three are not the same length.
var captured49 = []string{
	"0a49894e61bc006afc00003c104042f7c005164690ee14343c9000c6c20d003520016000",
	"0a49a14e61bc006afc60003c1701373fc1051eb00f34208ac000c6964400164690ee14343c9000",
	"0a49a14e61bc006afcc0003c103c8a53c105500700cc0400e12951101eb00f34208ac000c69640",
}

// parse49 runs a message through the whole path: bits, sync word, CRC and
// Decode.
func parse49(t *testing.T, msg string) Frame {
	t.Helper()
	by, err := hex.DecodeString(msg)
	if err != nil {
		t.Fatalf("bad hex: %v", err)
	}
	f, ok := Parse(encode(by))
	if !ok {
		t.Fatal("no frame")
	}
	return f
}

func TestDecode49Captured(t *testing.T) {
	for _, tc := range []struct {
		name    string
		msg     string
		when    time.Time
		reading uint64
		usage   []int
	}{
		{
			"one wide hour", captured49[0],
			time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), 96532290,
			[]int{1121, 150, 494, 1076, 2499, 1728, 44, 13, 595, 256, 6},
		},
		{
			"four wide hours, newest first", captured49[1],
			time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC), 96550711,
			[]int{3041, 9279, 3240, 1728, 1129, 4, 1121, 150, 494, 1076, 2499},
		},
		{
			"four wide hours in the middle", captured49[2],
			time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), 96555914,
			[]int{5, 7, 204, 4, 542, 4441, 3041, 9279, 3240, 1728, 1129},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := parse49(t, tc.msg)
			if !f.CRCOK || !f.KnownType {
				t.Errorf("CRCOK %v, KnownType %v", f.CRCOK, f.KnownType)
			}
			if f.Message != Reading || f.MTUID != 12345678 {
				t.Errorf("got %s, id %d", f.Message, f.MTUID)
			}
			if f.Reading != tc.reading || f.ReadingBits != 32 || f.Port != 1 {
				t.Errorf("reading %d (%d bits), port %d", f.Reading, f.ReadingBits, f.Port)
			}
			if !f.MeterTime.Equal(tc.when) {
				t.Errorf("meter time %v, want %v", f.MeterTime, tc.when)
			}
			if f.HasMeterAge {
				t.Errorf("age %v on a dated message", f.MeterAge)
			}
			if !reflect.DeepEqual(f.Usage, tc.usage) {
				t.Errorf("usage %v, want %v", f.Usage, tc.usage)
			}
			if f.Hex() != tc.msg {
				t.Errorf("bytes %s, want %s", f.Hex(), tc.msg)
			}
		})
	}
}

// Each message carries the eleven hours up to its own reading. Two of them
// six hours apart therefore overlap in five hours, which have to agree, and
// the six hours the newer one adds have to account for the difference
// between the two registers. Both hold right across the captured run, and
// they are what the width map is really being checked against: decoding any
// of these values at the wrong width shifts every later one and breaks the
// sum.
func TestUsage49AgreesWithRegister(t *testing.T) {
	const step = 6 // hours between these messages

	frames := make([]Frame, len(captured49))
	for i, msg := range captured49 {
		frames[i] = parse49(t, msg)
	}
	for i := 1; i < len(frames); i++ {
		older, newer := frames[i-1], frames[i]
		if got := newer.MeterTime.Sub(older.MeterTime); got != step*time.Hour {
			t.Fatalf("messages %d and %d are %v apart", i-1, i, got)
		}
		sum := 0
		for _, u := range newer.Usage[:step] {
			sum += u
		}
		if delta := newer.Reading - older.Reading; uint64(sum) != delta {
			t.Errorf("newest %d hours of message %d add up to %d, the register moved %d",
				step, i, sum, delta)
		}
		if !reflect.DeepEqual(newer.Usage[step:], older.Usage[:11-step]) {
			t.Errorf("overlapping hours disagree: %v and %v",
				newer.Usage[step:], older.Usage[:11-step])
		}

		// Hours should put the older message's reading on the hour the
		// older message ends at.
		hours := newer.Hours(newer.MeterTime)
		if len(hours) != 11 {
			t.Fatalf("%d hours", len(hours))
		}
		h := hours[10-step]
		if !h.End.Equal(older.MeterTime) || h.Reading != older.Reading {
			t.Errorf("hour %+v, want %v reading %d", h, older.MeterTime, older.Reading)
		}
	}
}
