// Package metrics keeps counts of what rtl_aclara has heard and serves them
// in the Prometheus text format.
//
// The format is simple enough to write by hand, which keeps the program free
// of third-party dependencies.
package metrics

import (
	"fmt"
	"io"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/directionless/rtl_aclara/frame"
)

// What became of a detected burst.
const (
	Decoded      = "decoded"       // a message with a good CRC
	NoModulation = "no_modulation" // power but no FSK found
	NoSync       = "no_sync"       // FSK but no sync word
	BadCRC       = "bad_crc"       // a sync word but a failed CRC
)

// The activities service_last_activity_timestamp_seconds reports: what this
// program is for. A fixed list.
const (
	activityDecode = "decode" // a message passed its CRC
	activityPush   = "push"   // a push worked, or there was nothing to push
)

// register is the last reading heard from one port of an MTU.
type register struct {
	reading   uint64
	heard     time.Time // when we heard it, by our clock
	meterTime time.Time // the time in the message; zero when it has none
	age       float64   // seconds old by the meter's account, when hasAge
	hasAge    bool
}

type meter struct {
	lastSeen  time.Time
	levelDB   float64
	registers map[int]register  // by port
	frames    map[string]uint64 // by message kind
}

// Registry holds the counts. All methods are safe to call on a nil Registry,
// where they do nothing, and from several goroutines.
type Registry struct {
	mu        sync.Mutex
	now       func() time.Time
	start     time.Time
	version   string
	revision  string
	samples   int64
	noiseDB   float64
	haveNoise bool
	bursts    map[string]uint64
	lastFrame time.Time
	meters    map[uint32]*meter

	pushing      bool // set by the first call to Push
	pushed       uint64
	pushFailures uint64
	lastPush     time.Time // the last push that worked
}

// New returns an empty Registry for a binary of this version (v0.3.1, or
// dev) built from this git commit.
func New(version, revision string) *Registry {
	return &Registry{
		now:      time.Now,
		start:    time.Now(),
		version:  version,
		revision: revision,
		bursts:   map[string]uint64{Decoded: 0, NoModulation: 0, NoSync: 0, BadCRC: 0},
		meters:   map[uint32]*meter{},
	}
}

// Stream records how many samples have been read in all and the current
// noise floor in dB relative to full scale. haveNoise is false until the
// floor is known.
func (r *Registry) Stream(samples int64, noiseDB float64, haveNoise bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.samples, r.noiseDB, r.haveNoise = samples, noiseDB, haveNoise
}

// Burst counts one detected burst by what became of it.
func (r *Registry) Burst(result string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bursts[result]++
	if result == Decoded {
		r.lastFrame = r.now()
	}
}

// Push records one attempt to push points: how many went, and whether it
// failed. The push metrics appear once it has been called.
func (r *Registry) Push(sent int, failed bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pushing = true
	r.pushed += uint64(sent) //nolint:gosec // a count of points, never negative
	if failed {
		r.pushFailures++
	} else {
		r.lastPush = r.now()
	}
}

// Meter records a good frame from a meter whose metrics are wanted. heard
// is when the frame arrived.
func (r *Registry) Meter(f frame.Frame, heard time.Time, levelDB float64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.meters[f.MTUID]
	if m == nil {
		m = &meter{registers: map[int]register{}, frames: map[string]uint64{}}
		r.meters[f.MTUID] = m
	}
	m.lastSeen, m.levelDB = heard, levelDB
	m.frames[f.Message]++
	if f.Message == frame.Reading {
		g := register{reading: f.Reading, heard: heard, meterTime: f.MeterTime}
		switch {
		case !f.MeterTime.IsZero():
			g.age, g.hasAge = float64(heard.Sub(f.MeterTime).Milliseconds())/1000, true
		case f.HasMeterAge:
			g.age, g.hasAge = f.MeterAge.Seconds(), true
		}
		m.registers[f.Port] = g
	}
}

// family collects the lines of one metric.
type family struct {
	name, kind, help string
	lines            []string
}

func (f *family) add(labels string, v float64) {
	f.lines = append(f.lines, f.name+labels+" "+strconv.FormatFloat(v, 'g', -1, 64))
}

func seconds(t time.Time) float64 { return float64(t.UnixMilli()) / 1000 }

// WriteTo writes every metric in the Prometheus text format.
func (r *Registry) WriteTo(w io.Writer) (int64, error) {
	r.mu.Lock()
	fams := r.service()
	fams = append(fams, r.radio()...)
	fams = append(fams, r.meterFamilies()...)
	r.mu.Unlock()
	fams = append(fams, process(r.start)...)

	var b strings.Builder
	for _, f := range fams {
		if len(f.lines) == 0 {
			continue
		}
		sort.Strings(f.lines)
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n%s\n", f.name, f.help, f.name, f.kind, strings.Join(f.lines, "\n"))
	}
	n, err := io.WriteString(w, b.String())
	return int64(n), err
}

// service returns the metrics every homelab service exports under the same
// names, for the shared Service dashboard.
func (r *Registry) service() []*family {
	info := &family{name: "service_build_info", kind: "gauge", help: "Always 1. The labels say which build this is."}
	info.add(fmt.Sprintf(`{goarch=%q,goos=%q,goversion=%q,revision=%q,version=%q}`,
		runtime.GOARCH, runtime.GOOS, runtime.Version(), r.revision, r.version), 1)

	// Each activity is absent until it first succeeds.
	last := &family{name: "service_last_activity_timestamp_seconds", kind: "gauge", help: "When the service last did each part of its job, as a Unix time."}
	if !r.lastFrame.IsZero() {
		last.add(fmt.Sprintf(`{activity=%q}`, activityDecode), seconds(r.lastFrame))
	}
	if !r.lastPush.IsZero() {
		last.add(fmt.Sprintf(`{activity=%q}`, activityPush), seconds(r.lastPush))
	}
	return []*family{info, last}
}

// radio returns the metrics about the processing itself.
func (r *Registry) radio() []*family {
	samples := &family{name: "rtl_aclara_samples_total", kind: "counter", help: "Samples read from rtl_tcp. Its rate should equal the sample rate."}
	samples.add("", float64(r.samples))

	noise := &family{name: "rtl_aclara_noise_floor_dbfs", kind: "gauge", help: "Noise floor in dB relative to full scale."}
	if r.haveNoise {
		noise.add("", r.noiseDB)
	}

	bursts := &family{name: "rtl_aclara_bursts_total", kind: "counter", help: "Bursts detected, by what became of them."}
	for result, n := range r.bursts {
		bursts.add(fmt.Sprintf(`{result=%q}`, result), float64(n))
	}

	last := &family{name: "rtl_aclara_last_frame_timestamp_seconds", kind: "gauge", help: "When the last message with a good CRC was decoded, from any meter."}
	if !r.lastFrame.IsZero() {
		last.add("", seconds(r.lastFrame))
	}
	pushed := &family{name: "rtl_aclara_push_points_total", kind: "counter", help: "Hourly points pushed. Each message's points include repeats of earlier ones."}
	failures := &family{name: "rtl_aclara_push_failures_total", kind: "counter", help: "Pushes that failed. The points are kept and tried again."}
	if r.pushing {
		pushed.add("", float64(r.pushed))
		failures.add("", float64(r.pushFailures))
	}
	return []*family{samples, noise, bursts, last, pushed, failures}
}

// meterFamilies returns the per-meter metrics.
func (r *Registry) meterFamilies() []*family {
	reading := &family{name: "aclara_mtu_reading", kind: "gauge", help: "Last reading heard: the register's own count, in the register's unit. port is 1, or 2 for an MTU's second register."}
	seen := &family{name: "aclara_mtu_last_seen_timestamp_seconds", kind: "gauge", help: "When the meter was last heard."}
	frames := &family{name: "aclara_mtu_frames_total", kind: "counter", help: "Messages decoded from the meter, by kind."}
	level := &family{name: "aclara_mtu_level_dbfs", kind: "gauge", help: "Signal level of the meter's last message, in dB relative to full scale."}
	heard := &family{name: "aclara_mtu_reading_heard_timestamp_seconds", kind: "gauge", help: "When that reading was heard, by this machine's clock."}
	meterTime := &family{name: "aclara_mtu_reading_meter_timestamp_seconds", kind: "gauge", help: "The date and hour the meter put in that reading's message, by the meter's own clock. Absent when the message carries no date."}
	age := &family{name: "aclara_mtu_reading_meter_age_seconds", kind: "gauge", help: "How old that reading was when it was heard, by the meter's account: heard time minus meter time, or the meter's own count of seconds from MTUs that send that instead of a date."}
	for id, m := range r.meters {
		l := fmt.Sprintf(`{mtu_id="%d"}`, id)
		seen.add(l, seconds(m.lastSeen))
		level.add(l, m.levelDB)
		for port, g := range m.registers {
			pl := fmt.Sprintf(`{mtu_id="%d",port="%d"}`, id, port)
			reading.add(pl, float64(g.reading))
			heard.add(pl, seconds(g.heard))
			if !g.meterTime.IsZero() {
				meterTime.add(pl, seconds(g.meterTime))
			}
			if g.hasAge {
				age.add(pl, g.age)
			}
		}
		for kind, n := range m.frames {
			frames.add(fmt.Sprintf(`{mtu_id="%d",message=%q}`, id, kind), float64(n))
		}
	}
	return []*family{reading, heard, meterTime, age, seen, frames, level}
}

// process returns a few metrics about this process, under the names the
// Prometheus Go client uses, so stock dashboards and alerts find them.
func process(start time.Time) []*family {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	info := &family{name: "go_info", kind: "gauge", help: "Go version this was built with."}
	info.add(fmt.Sprintf(`{version=%q}`, runtime.Version()), 1)
	routines := &family{name: "go_goroutines", kind: "gauge", help: "Goroutines that currently exist."}
	routines.add("", float64(runtime.NumGoroutine()))
	alloc := &family{name: "go_memstats_alloc_bytes", kind: "gauge", help: "Bytes of heap objects in use."}
	alloc.add("", float64(ms.Alloc))
	sys := &family{name: "go_memstats_sys_bytes", kind: "gauge", help: "Bytes of memory obtained from the system."}
	sys.add("", float64(ms.Sys))
	started := &family{name: "process_start_time_seconds", kind: "gauge", help: "When the process started."}
	started.add("", seconds(start))
	cpu := &family{name: "process_cpu_seconds_total", kind: "counter", help: "User and system CPU time spent."}
	if v, ok := cpuSeconds(); ok {
		cpu.add("", v)
	}
	rss := &family{name: "process_resident_memory_bytes", kind: "gauge", help: "Resident memory size in bytes."}
	if v, ok := residentBytes(); ok {
		rss.add("", v)
	}
	openFDs := &family{name: "process_open_fds", kind: "gauge", help: "Number of open file descriptors."}
	if v, ok := openFileDescriptors(); ok {
		openFDs.add("", v)
	}
	maxFDs := &family{name: "process_max_fds", kind: "gauge", help: "Maximum number of open file descriptors."}
	if v, ok := maxFileDescriptors(); ok {
		maxFDs.add("", v)
	}
	return []*family{info, routines, alloc, sys, started, cpu, rss, openFDs, maxFDs}
}

// ServeHTTP serves the metrics.
func (r *Registry) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = r.WriteTo(w) // fails only when the client has stopped reading
}
