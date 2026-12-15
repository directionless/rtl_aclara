// rtl_aclara decodes Aclara STAR water-meter MTU transmissions.
//
// It reads samples from rtl_tcp, or from capture files given as arguments
// (.cu8, as `rtl_433 -S all` writes them). What it does with the messages
// that pass their CRC is up to the flags: -o writes a JSON line per
// message, -metrics-addr serves Prometheus metrics, and each hour of every
// meter's history goes out as a JSON line (-hours-out) or as InfluxDB line
// protocol (-push-url).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/directionless/rtl_aclara/demod"
	"github.com/directionless/rtl_aclara/frame"
	"github.com/directionless/rtl_aclara/output/lineproto"
	"github.com/directionless/rtl_aclara/output/metrics"
	"github.com/directionless/rtl_aclara/rtltcp"
)

// version and revision are set when building with make: version to what
// `git describe --tags --always --dirty` says (the tag itself, for a
// release), revision to the commit.
var version, revision string

// description heads the usage text.
const description = `rtl_aclara reads Aclara STAR water meters over the air with an RTL-SDR
stick. It decodes the meters' radio transmissions, from rtl_tcp or from
saved capture files, and gives each meter's reading, its hourly usage and
its ID, as JSON lines, Prometheus metrics or InfluxDB line protocol. It
only listens; it never transmits.

https://github.com/directionless/rtl_aclara

`

// buildVersion returns the version this binary was built from: the one make
// set, or else the one the Go toolchain works out from git by itself, which
// says the same in another form, or else "dev" (go run, or a build outside
// git).
func buildVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

// buildRevision returns the git commit this binary was built from: the one
// make set, or else the one the Go toolchain recorded, or else "unknown".
func buildRevision() string {
	if revision != "" {
		return revision
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" && s.Value != "" {
				return s.Value
			}
		}
	}
	return "unknown"
}

// record is the JSON line for one message. The README describes every
// field.
type record struct {
	Record      string   `json:"record"` // "message"
	HeardTime   string   `json:"heard_time,omitempty"`
	File        string   `json:"file,omitempty"`
	MTUID       uint32   `json:"mtu_id"`
	Message     string   `json:"message"`
	Reading     *uint64  `json:"reading,omitempty"`
	ReadingBits int      `json:"reading_bits,omitempty"`
	Port        int      `json:"port,omitempty"`
	MeterTime   string   `json:"meter_time,omitempty"`
	MeterAgeS   *float64 `json:"meter_age_s,omitempty"`
	Usage       []int    `json:"usage_newest_first,omitempty"`
	Flags       string   `json:"flags,omitempty"`
	Hex         string   `json:"hex"`
	KnownType   bool     `json:"known_type"`
	CRCOK       bool     `json:"crc_ok"`
	OffsetHz    int      `json:"offset_hz"`
	BurstMs     float64  `json:"burst_ms"`
	LevelDB     float64  `json:"level_db"`
	NoiseDB     float64  `json:"noise_db"`
}

// hourRecord is the JSON line for one hour of a register's history, worked
// out from a reading message. Each such message gives eleven of them.
type hourRecord struct {
	Record    string `json:"record"` // "hour"
	MTUID     uint32 `json:"mtu_id"`
	Port      int    `json:"port"`
	EndTime   string `json:"end_time"`
	Usage     int    `json:"usage"`
	Reading   uint64 `json:"reading"`
	TimeFrom  string `json:"time_from"` // "meter_time" or "meter_age"
	HeardTime string `json:"heard_time,omitempty"`
	File      string `json:"file,omitempty"`
}

// idList is the repeatable -id flag.
type idList map[uint32]bool

func (l idList) String() string { return fmt.Sprint(map[uint32]bool(l)) }

func (l idList) Set(s string) error {
	v, err := strconv.ParseUint(s, 10, 32)
	if err != nil {
		return fmt.Errorf("an MTU ID is a number, as printed on the label: %w", err)
	}
	l[uint32(v)] = true
	return nil
}

// decoder turns bursts into output lines.
type decoder struct {
	fs      float64
	ids     idList
	verbose bool
	out     *json.Encoder     // nil when there is no -o
	hours   *json.Encoder     // nil when there is no -hours-out
	m       *metrics.Registry // nil when metrics are off
	push    *lineproto.Pusher // nil when there is no -push-url

	bursts, frames, badCRC int
}

// dbfs converts an RMS amplitude to dB relative to full scale (8-bit I/Q).
func dbfs(level float64) float64 {
	if level <= 0 {
		return math.Inf(-1)
	}
	return math.Round(200*math.Log10(level/(127.5*math.Sqrt2))) / 10
}

// burst handles one burst. when is its time (zero for files); file is the
// capture it came from, if any.
func (d *decoder) burst(b demod.Burst, when time.Time, file string) {
	d.bursts++
	ms := math.Round(float64(b.Length)*10000/d.fs) / 10
	bits, car, ok := demod.Slice(b.Samples, d.fs, b.Lead)
	if !ok {
		d.m.Burst(metrics.NoModulation)
		d.logf("%sburst of %.1f ms at %.1f dB: no modulation found", prefix(file), ms, dbfs(b.Level))
		return
	}
	f, ok := frame.Parse(bits)
	if !ok {
		d.m.Burst(metrics.NoSync)
		d.logf("%sburst of %.1f ms at %.1f dB, offset %.0f Hz: no sync word", prefix(file), ms, dbfs(b.Level), car)
		return
	}
	if !f.CRCOK {
		d.badCRC++
		d.m.Burst(metrics.BadCRC)
		d.logf("%sburst of %.1f ms at %.1f dB, offset %.0f Hz: bad CRC, bytes %s", prefix(file), ms, dbfs(b.Level), car, f.Hex())
		return
	}
	d.frames++
	d.m.Burst(metrics.Decoded)
	if len(d.ids) > 0 && !d.ids[f.MTUID] {
		return
	}
	d.m.Meter(f, when, dbfs(b.Level))
	var hours []frame.Hour
	if end, ok := f.ReadingTime(when); ok {
		hours = f.Hours(end)
	}
	d.push.Add(f.MTUID, f.Port, hours)
	d.message(b, f, when, file, car, ms)
	d.hourLines(f, hours, when, file)
}

// message writes the JSON line for one message, if there is a -o.
func (d *decoder) message(b demod.Burst, f frame.Frame, when time.Time, file string, car, ms float64) {
	if d.out == nil {
		return
	}
	r := record{
		Record:    "message",
		File:      file,
		MTUID:     f.MTUID,
		Message:   f.Message,
		Hex:       f.Hex(),
		KnownType: f.KnownType,
		CRCOK:     f.CRCOK,
		OffsetHz:  int(math.Round(car)),
		BurstMs:   ms,
		LevelDB:   dbfs(b.Level),
		NoiseDB:   dbfs(b.Floor),
	}
	if !when.IsZero() {
		r.HeardTime = when.UTC().Format("2006-01-02T15:04:05.000Z07:00")
	}
	if f.Message == frame.Reading {
		r.Reading, r.ReadingBits = &f.Reading, f.ReadingBits
		r.Port, r.Usage = f.Port, f.Usage
		switch {
		case !f.MeterTime.IsZero():
			r.MeterTime = f.MeterTime.Format(time.RFC3339)
			if !when.IsZero() {
				age := float64(when.Sub(f.MeterTime).Milliseconds()) / 1000
				r.MeterAgeS = &age
			}
		case f.HasMeterAge:
			age := f.MeterAge.Seconds()
			r.MeterAgeS = &age
		}
		r.Flags = fmt.Sprintf("%02x %02x %02x", f.Flags[0], f.Flags[1], f.Flags[2])
	}
	if err := d.out.Encode(r); err != nil {
		log.Fatalf("writing output: %v", err)
	}
}

// hourLines writes the JSON lines for one message's hours, if there is a
// -hours-out.
func (d *decoder) hourLines(f frame.Frame, hours []frame.Hour, when time.Time, file string) {
	if d.hours == nil {
		return
	}
	heard := ""
	if !when.IsZero() {
		heard = when.UTC().Format("2006-01-02T15:04:05.000Z07:00")
	}
	from := "meter_time"
	if f.MeterTime.IsZero() {
		from = "meter_age"
	}
	for _, h := range hours {
		hr := hourRecord{
			Record:    "hour",
			MTUID:     f.MTUID,
			Port:      f.Port,
			EndTime:   h.End.Format(time.RFC3339),
			Usage:     h.Usage,
			Reading:   h.Reading,
			TimeFrom:  from,
			HeardTime: heard,
			File:      file,
		}
		if err := d.hours.Encode(hr); err != nil {
			log.Fatalf("writing output: %v", err)
		}
	}
}

// openOutput returns where the JSON lines go: nil for nowhere, standard
// output for "-" or "stdout", and otherwise the named file, appended to.
func openOutput(dest string) (io.Writer, error) {
	switch dest {
	case "":
		return nil, nil
	case "-", "stdout":
		return os.Stdout, nil
	}
	f, err := os.OpenFile(dest, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func prefix(file string) string {
	if file == "" {
		return ""
	}
	return file + ": "
}

func (d *decoder) logf(format string, args ...any) {
	if d.verbose {
		log.Printf(format, args...)
	}
}

// file decodes one capture file, as its own short stream.
func (d *decoder) file(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	name := filepath.Base(path)
	before := d.bursts
	det := demod.NewDetector(d.fs, func(b demod.Burst) { d.burst(b, time.Time{}, name) })
	det.Write(data)
	det.Flush()
	if d.bursts == before {
		d.logf("%s: no burst", name)
	}
	return nil
}

// stream decodes samples from r until it fails.
func (d *decoder) stream(r io.Reader) error {
	var det *demod.Detector
	det = demod.NewDetector(d.fs, func(b demod.Burst) {
		// The burst started this many samples before the newest one.
		ago := time.Duration(float64(det.Total()-b.Start) / d.fs * float64(time.Second))
		d.burst(b, time.Now().Add(-ago), "")
	})
	buf := make([]byte, 32768)
	status := time.Now()
	for {
		n, err := r.Read(buf)
		det.Write(buf[:n])
		d.m.Stream(det.Total(), dbfs(det.Floor()), det.Floor() > 0)
		if err != nil {
			return err
		}
		if time.Since(status) >= time.Minute {
			status = time.Now()
			d.logf("noise %.1f dB, %d bursts, %d good frames, %d bad CRCs", dbfs(det.Floor()), d.bursts, d.frames, d.badCRC)
		}
	}
}

func main() {
	log.SetFlags(0)
	ids := idList{}
	server := flag.String("server", "127.0.0.1:1234", "rtl_tcp address")
	freq := flag.Uint("freq", 0, "frequency in Hz, as printed on the MTU's label (F1 carries the readings); required unless files are given")
	rate := flag.Uint("rate", 250000, "sample rate in samples per second")
	gain := flag.String("gain", "auto", "tuner gain in dB, or auto")
	output := flag.String("o", "", "write one JSON line per message here: - or stdout for standard output, anything else is a file to append to (default: nowhere)")
	hoursOut := flag.String("hours-out", "", "write one JSON line per hour of history here; takes the same values as -o, and may be the same place (default: nowhere)")
	pushURL := flag.String("push-url", "", "push each hour of history as InfluxDB line protocol to this URL, for example http://127.0.0.1:8428/write for VictoriaMetrics (default: off)")
	verbose := flag.Bool("v", false, "log every burst that didn't decode, and a status line each minute, to stderr")
	metricsAddr := flag.String("metrics-addr", "", "serve Prometheus metrics on this address at /metrics, for example :9110 (default: off)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Var(ids, "id", "only output this MTU ID, as JSON, as metrics and in pushes; repeat for several (default: every meter heard)")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), description)
		fmt.Fprintf(flag.CommandLine.Output(), "Usage:\n  rtl_aclara -freq HZ [flags]      decode from rtl_tcp\n  rtl_aclara [flags] FILE.cu8 ...  decode capture files\n\nFlags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if *showVersion {
		fmt.Fprintln(os.Stdout, "rtl_aclara", buildVersion())
		return
	}

	// rtl_tcp takes both as 32-bit numbers.
	if *freq > math.MaxUint32 || *rate > math.MaxUint32 {
		log.Fatalf("-freq and -rate can be at most %d", uint32(math.MaxUint32))
	}

	d := &decoder{fs: float64(*rate), ids: ids, verbose: *verbose}
	w, err := openOutput(*output)
	if err != nil {
		log.Fatal(err)
	}
	if w != nil {
		d.out = json.NewEncoder(w)
	}
	hw, err := openOutput(*hoursOut)
	if err != nil {
		log.Fatal(err)
	}
	if hw != nil {
		d.hours = json.NewEncoder(hw)
	}
	if *pushURL != "" {
		d.push = lineproto.New(*pushURL)
		d.push.Logf = log.Printf
	}

	if flag.NArg() > 0 {
		if w == nil && hw == nil && d.push == nil && !*verbose {
			log.Fatal("nothing to output: give -o (-o - prints to standard output), -hours-out, -push-url or -v")
		}
		for _, path := range flag.Args() {
			if err := d.file(path); err != nil {
				log.Fatal(err)
			}
		}
		if err := d.push.Flush(); err != nil {
			log.Fatalf("push: %v", err)
		}
		d.logf("%d files, %d bursts, %d good frames, %d bad CRCs", flag.NArg(), d.bursts, d.frames, d.badCRC)
		return
	}

	if *freq == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if w == nil && hw == nil && *metricsAddr == "" && d.push == nil && !*verbose {
		log.Fatal("nothing to output: give -o (-o - prints to standard output), -hours-out, -metrics-addr, -push-url or -v")
	}
	log.Printf("rtl_aclara %s", buildVersion())
	if *metricsAddr != "" {
		ln, err := new(net.ListenConfig).Listen(context.Background(), "tcp", *metricsAddr)
		if err != nil {
			log.Fatalf("metrics: %v", err)
		}
		d.m = metrics.New(buildVersion(), buildRevision())
		mux := http.NewServeMux()
		mux.Handle("/metrics", d.m)
		srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		go func() { log.Fatalf("metrics: %v", srv.Serve(ln)) }()
		log.Printf("serving metrics at http://%s/metrics", ln.Addr())
	}
	if d.push != nil {
		d.push.Report = d.m.Push
		d.m.Push(0, false) // so the counters exist from the start
		go d.push.Run(10 * time.Second)
		log.Printf("pushing hourly points to %s", *pushURL)
	}
	c, err := rtltcp.Dial(*server)
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()
	if err := c.SetSampleRate(uint32(*rate)); err != nil { //nolint:gosec // range checked after flag.Parse
		log.Fatal(err)
	}
	if err := c.SetFrequency(uint32(*freq)); err != nil { //nolint:gosec // range checked after flag.Parse
		log.Fatal(err)
	}
	if *gain == "auto" {
		err = c.SetAutoGain()
	} else {
		var db float64
		if db, err = strconv.ParseFloat(*gain, 64); err == nil {
			err = c.SetGain(db)
		}
	}
	if err != nil {
		log.Fatalf("setting the gain: %v", err)
	}
	log.Printf("connected to rtl_tcp at %s (tuner type %d); listening on %d Hz at %d samples/s", *server, c.TunerType, *freq, *rate)

	// rtl_tcp starts streaming at its own settings before ours take
	// effect. Drop the first half second.
	if _, err := io.CopyN(io.Discard, c, int64(*rate)); err != nil { //nolint:gosec // range checked after flag.Parse
		log.Fatalf("reading from rtl_tcp: %v", err)
	}
	// The connection ending is an error: exit and let the service manager
	// restart us.
	log.Fatalf("reading from rtl_tcp: %v", d.stream(c))
}
