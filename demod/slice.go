// Package demod turns radio samples into the bits of Aclara STAR MTU bursts.
//
// It has two parts. Detector cuts bursts out of a continuous sample stream by
// signal power. Slice turns one burst's samples into bits. Neither knows what
// the bits mean; that is package frame's job.
//
// The signal is two-level FSK: the carrier sits about 2 kHz above or below
// its centre for a 1 or a 0, with no other coding (NRZ), at 7231.5 bits per
// second. A burst lasts 40 to 55 ms. At the 250 kHz sample rate used here a
// bit is about 35 samples long and the two frequencies are only 4 kHz apart
// in a 250 kHz wide band, so the signal has to be filtered down before the
// two can be told apart.
//
// Detector:
//
//  1. Measure the level of each half-millisecond block of samples.
//  2. Keep the median level of the last two seconds as the noise floor.
//  3. A burst is a run of blocks more than 1.6 times the floor, at least
//     20 ms long. Hand it on with 1 ms either side.
//
// Slice, on one burst:
//
//  1. Find how far off the tuned frequency the burst is, from the bare
//     carrier it begins with. Cheap sticks are tens of kHz off.
//  2. Shift the burst so its centre is at zero, and low-pass it with two
//     moving averages.
//  3. Take the frequency at each sample (the change in phase from the one
//     before), and smooth it.
//  4. Find where the modulation starts. From the preamble, take the two
//     frequency levels and the point midway between them.
//  5. Find every crossing of that midpoint, ignoring wiggles that don't
//     get a quarter of the way to either level.
//  6. Fit a straight line through the crossings to get the bit clock: when
//     the first bit starts and how long a bit is.
//  7. Read the frequency at the middle of each bit: above the midpoint is
//     a 1.
//
// The method is a port of reference/decode_cu8.py.
package demod

import (
	"math"
	"math/cmplx"
	"sort"
)

// BitRate is the MTU's bit rate in bits per second, as measured.
const BitRate = 7231.5

// box is a moving average over n samples.
func box(x []float64, n int) []float64 {
	if len(x) < n {
		return nil
	}
	out := make([]float64, 0, len(x)-n+1)
	s := 0.0
	for _, v := range x[:n] {
		s += v
	}
	out = append(out, s/float64(n))
	for k := n; k < len(x); k++ {
		s += x[k] - x[k-n]
		out = append(out, s/float64(n))
	}
	return out
}

// fm returns the instantaneous frequency in Hz.
func fm(z []complex128, fs float64) []float64 {
	if len(z) < 2 {
		return nil
	}
	out := make([]float64, len(z)-1)
	for k := 1; k < len(z); k++ {
		out[k-1] = cmplx.Phase(z[k]*cmplx.Conj(z[k-1])) * fs / (2 * math.Pi)
	}
	return out
}

func sorted(x []float64) []float64 {
	s := append([]float64(nil), x...)
	sort.Float64s(s)
	return s
}

// Slice turns one burst into bits (0 or 1, 1 being the higher frequency).
//
// z must start lead samples before the burst and run lead samples past its
// end, as Detector delivers it. It also returns the burst's carrier offset
// from the tuned frequency in Hz. ok is false when no modulation is found.
func Slice(z []complex128, fs float64, lead int) (bits []byte, carrierHz float64, ok bool) {
	// Carrier offset from the unmodulated lead-in.
	coarse := box(fm(z, fs), 17)
	a, b := lead+int(.0015*fs), min(lead+int(.005*fs), len(coarse))
	if a >= b {
		return nil, 0, false
	}
	seg := sorted(coarse[a:b])
	car := seg[len(seg)/2]

	// Channel filter: carrier to DC, two cascaded moving averages, then FM.
	w := -2 * math.Pi * car / fs
	re := make([]float64, len(z))
	im := make([]float64, len(z))
	for k, v := range z {
		v *= cmplx.Rect(1, w*float64(k))
		re[k], im[k] = real(v), imag(v)
	}
	n := max(3, int(fs/16667))
	re, im = box(box(re, n), n), box(box(im, n), n)
	zf := make([]complex128, len(re))
	for k := range re {
		zf[k] = complex(re[k], im[k])
	}
	x := box(fm(zf, fs), 9)
	end := len(x) - lead - 60

	// Start of modulation, then the mid level and deviation from the preamble.
	st := -1
	for k := 2 * lead; k < end-5; k++ {
		if math.Abs(x[k]) > 1000 && math.Abs(x[k+5]) > 1000 {
			st = k
			break
		}
	}
	if st < 0 {
		return nil, car, false
	}
	a, b = st+100, min(st+int(.01*fs), len(x))
	if a >= b {
		return nil, car, false
	}
	seg = sorted(x[a:b])
	lo, hi := seg[len(seg)/10], seg[len(seg)*9/10]
	mid, dev := (lo+hi)/2, (hi-lo)/2
	for k := range x {
		x[k] -= mid
	}

	// Edges with hysteresis, then a straight-line fit for the bit clock.
	var edges []float64
	state, h := -1, dev/4
	for k := max(st-40, 0); k < end; k++ {
		switch {
		case state < 0:
			if x[k] > h {
				state = 1
			} else if x[k] < -h {
				state = 0
			}
		case (state == 1 && x[k] < -h) || (state == 0 && x[k] > h):
			j := k
			for j >= 0 && (x[j] < 0) == (x[k] < 0) {
				j--
			}
			if j >= 0 {
				edges = append(edges, float64(j)+x[j]/(x[j]-x[j+1]))
			}
			state = 1 - state
		}
	}
	if len(edges) < 40 {
		return nil, car, false
	}
	t := fs / BitRate
	idx := make([]float64, len(edges))
	for k := 1; k < len(edges); k++ {
		idx[k] = idx[k-1] + math.Max(1, math.RoundToEven((edges[k]-edges[k-1])/t))
	}
	var si, se, sii, sie float64
	for k, e := range edges {
		si += idx[k]
		se += e
		sii += idx[k] * idx[k]
		sie += idx[k] * e
	}
	cnt := float64(len(edges))
	t = (cnt*sie - si*se) / (cnt*sii - si*si)
	t0 := (se - t*si) / cnt

	for k := 0; ; k++ {
		p := int(math.RoundToEven(t0 + (float64(k)+.5)*t))
		if p >= end {
			break
		}
		if p < 0 {
			continue
		}
		if x[p] > 0 {
			bits = append(bits, 1)
		} else {
			bits = append(bits, 0)
		}
	}
	return bits, car, true
}
