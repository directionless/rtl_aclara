package frame

import (
	"encoding/hex"
	"reflect"
	"testing"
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
