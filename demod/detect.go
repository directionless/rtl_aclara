package demod

import (
	"math"
	"sort"
)

const (
	// A burst starts when a block's level rises above threshold times the
	// noise floor, and ends at the first block that doesn't.
	threshold = 1.6
	// The noise floor is the median block level over the last historyBlocks
	// blocks (2 s), recomputed every floorEvery blocks.
	historyBlocks = 4000
	floorEvery    = 40
	// Blocks kept before and after a burst. Together they are the 1 ms of
	// lead that Slice expects.
	leadBlocks = 2
)

// Burst is one stretch of signal cut from the stream.
type Burst struct {
	// Samples start Lead samples before the burst and run Lead past its end.
	Samples []complex128
	Lead    int
	// Start is the position in the stream of the burst's first sample,
	// counted in samples since the Detector was made.
	Start int64
	// Length of the burst itself, in samples.
	Length int
	// Level and Floor are RMS amplitudes, full scale being about 181
	// (8-bit I and Q).
	Level, Floor float64
}

// Detector cuts bursts out of a stream of 8-bit I/Q samples, as rtl_tcp
// sends them and as rtl_433 saves them (.cu8).
type Detector struct {
	fs   float64
	emit func(Burst)

	blk     int          // samples per block (0.5 ms)
	minBlks int          // shortest burst worth emitting (20 ms)
	maxBlks int          // longest (200 ms); anything longer isn't a meter
	cur     []complex128 // the block being filled
	odd     []byte       // a leftover I byte waiting for its Q
	total   int64        // samples consumed

	history []float64 // ring of block levels
	hpos    int
	since   int // blocks since the floor was computed
	floor   float64

	pre   [][]complex128 // the last leadBlocks blocks while idle
	state int
	buf   []complex128 // the burst so far, lead included
	start int64
	n     int     // blocks above threshold
	sum   float64 // sum of their mean powers
	tail  int
}

const (
	idle = iota
	inBurst
	inTail
	tooLong
)

// NewDetector returns a Detector for sample rate fs. emit is called once per
// burst, from inside Write or Flush.
func NewDetector(fs float64, emit func(Burst)) *Detector {
	blk := int(fs / 2000)
	return &Detector{
		fs:      fs,
		emit:    emit,
		blk:     blk,
		minBlks: int(math.Ceil(.02 * fs / float64(blk))),
		maxBlks: int(.2 * fs / float64(blk)),
		cur:     make([]complex128, 0, blk),
	}
}

// Total returns how many samples have been consumed.
func (d *Detector) Total() int64 { return d.total }

// Floor returns the current noise floor (RMS amplitude), 0 until known.
func (d *Detector) Floor() float64 { return d.floor }

// Write consumes interleaved unsigned 8-bit I and Q.
func (d *Detector) Write(iq []byte) {
	if len(d.odd) == 1 && len(iq) > 0 {
		d.sample(d.odd[0], iq[0])
		d.odd = d.odd[:0]
		iq = iq[1:]
	}
	for ; len(iq) >= 2; iq = iq[2:] {
		d.sample(iq[0], iq[1])
	}
	if len(iq) == 1 {
		d.odd = append(d.odd[:0], iq[0])
	}
}

// Flush ends the stream: a burst still in progress is emitted.
func (d *Detector) Flush() {
	if d.state == inBurst || d.state == inTail {
		d.finish()
	}
	d.state = idle
}

func (d *Detector) sample(i, q byte) {
	d.cur = append(d.cur, complex(float64(i)-127.5, float64(q)-127.5))
	d.total++
	if len(d.cur) == d.blk {
		d.block(d.cur)
		d.cur = make([]complex128, 0, d.blk)
	}
}

func (d *Detector) block(b []complex128) {
	p := 0.0
	for _, v := range b {
		p += real(v)*real(v) + imag(v)*imag(v)
	}
	p /= float64(len(b))
	level := math.Sqrt(p)

	if len(d.history) < historyBlocks {
		d.history = append(d.history, level)
	} else {
		d.history[d.hpos] = level
		d.hpos = (d.hpos + 1) % historyBlocks
	}
	d.since++
	if d.since >= floorEvery {
		s := append([]float64(nil), d.history...)
		sort.Float64s(s)
		d.floor = s[len(s)/2]
		d.since = 0
	}
	above := d.floor > 0 && level > threshold*d.floor

	switch d.state {
	case idle:
		if above {
			d.state = inBurst
			d.buf = d.buf[:0]
			// The floor needs floorEvery blocks before anything can
			// trigger, so pre always holds leadBlocks blocks here.
			for _, pb := range d.pre {
				d.buf = append(d.buf, pb...)
			}
			d.buf = append(d.buf, b...)
			d.start = d.total - int64(len(b))
			d.n, d.sum = 1, p
		}
	case inBurst:
		d.buf = append(d.buf, b...)
		switch {
		case !above:
			d.tail = 1
			d.state = inTail
		case d.n >= d.maxBlks:
			d.state = tooLong
		default:
			d.n++
			d.sum += p
		}
	case inTail:
		d.buf = append(d.buf, b...)
		d.tail++
		if d.tail >= leadBlocks {
			d.finish()
			d.state = idle
		}
	case tooLong:
		if !above {
			d.state = idle
		}
	}

	d.pre = append(d.pre, b)
	if len(d.pre) > leadBlocks {
		d.pre = d.pre[1:]
	}
}

func (d *Detector) finish() {
	if d.n < d.minBlks {
		return
	}
	d.emit(Burst{
		Samples: append([]complex128(nil), d.buf...),
		Lead:    leadBlocks * d.blk,
		Start:   d.start,
		Length:  d.n * d.blk,
		Level:   math.Sqrt(d.sum / float64(d.n)),
		Floor:   d.floor,
	})
}
