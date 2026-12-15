package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/directionless/rtl_aclara/output/lineproto"
	"github.com/directionless/rtl_aclara/output/metrics"
)

// These tests need real captures, which aren't in the repo. Point
// ACLARA_CAPTURES at a directory of .cu8 files to run them:
//
//	ACLARA_CAPTURES=$PWD/captures/waterscan-f1 go test ./cmd/rtl_aclara

func captures(t *testing.T) []string {
	dir := os.Getenv("ACLARA_CAPTURES")
	if dir == "" {
		t.Skip("ACLARA_CAPTURES is not set")
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.cu8"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no .cu8 files in %s", dir)
	}
	sort.Strings(files)
	return files
}

// hexes returns the "hex" field of every output line, sorted.
func hexes(t *testing.T, out []byte) []string {
	var got []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var r struct {
			Hex   string `json:"hex"`
			CRCOK bool   `json:"crc_ok"`
		}
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatalf("bad output line %q: %v", sc.Text(), err)
		}
		if r.CRCOK {
			got = append(got, r.Hex)
		}
	}
	sort.Strings(got)
	return got
}

func decodeFiles(t *testing.T, files []string) []string {
	var out bytes.Buffer
	d := &decoder{fs: 250000, out: json.NewEncoder(&out)}
	for _, f := range files {
		if err := d.file(f); err != nil {
			t.Fatal(err)
		}
	}
	return hexes(t, out.Bytes())
}

// The captures played back end to end as one stream, the way rtl_tcp
// delivers samples, must give the same frames as decoding them one by one.
func TestStreamMatchesFiles(t *testing.T) {
	files := captures(t)
	want := decodeFiles(t, files)

	var readers []io.Reader
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fh.Close() })
		readers = append(readers, fh)
	}
	var out bytes.Buffer
	d := &decoder{fs: 250000, out: json.NewEncoder(&out)}
	if err := d.stream(io.MultiReader(readers...)); err != io.EOF {
		t.Fatal(err)
	}
	got := hexes(t, out.Bytes())
	t.Logf("%d files: %d frames one by one, %d as a stream", len(files), len(want), len(got))
	if len(want) == 0 || !equalStrings(got, want) {
		t.Errorf("stream decoding differs from file decoding:\n stream %v\n files  %v", got, want)
	}
}

// The Go decoder and the Python reference must agree on every capture.
func TestMatchesPythonReference(t *testing.T) {
	files := captures(t)
	py, err := exec.CommandContext(t.Context(), "python3", append([]string{"../../reference/decode_cu8.py"}, files...)...).Output()
	if err != nil {
		t.Skipf("can't run the Python reference: %v", err)
	}
	want, got := hexes(t, py), decodeFiles(t, files)
	t.Logf("%d files: %d frames from Python, %d from Go", len(files), len(want), len(got))
	if len(want) == 0 || !equalStrings(got, want) {
		t.Errorf("decoders disagree:\n go     %v\n python %v", got, want)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// With metrics on, a stream of captures must leave one "decoded" burst and
// one per-meter frame count for every frame it printed.
func TestStreamMetrics(t *testing.T) {
	files := captures(t)
	var readers []io.Reader
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fh.Close() })
		readers = append(readers, fh)
	}
	var out bytes.Buffer
	d := &decoder{fs: 250000, out: json.NewEncoder(&out), m: metrics.New("dev", "test")}
	if err := d.stream(io.MultiReader(readers...)); err != io.EOF {
		t.Fatal(err)
	}
	var b strings.Builder
	if _, err := d.m.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	text := b.String()

	sum := func(prefix string) (total float64) {
		for _, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(line, prefix) {
				var v float64
				if _, err := fmt.Sscan(line[strings.LastIndex(line, " ")+1:], &v); err != nil {
					t.Fatalf("bad line %q", line)
				}
				total += v
			}
		}
		return total
	}
	printed := float64(len(hexes(t, out.Bytes())))
	if got := sum(`rtl_aclara_bursts_total{result="decoded"}`); got != printed || printed == 0 {
		t.Errorf("decoded bursts %v, printed frames %v", got, printed)
	}
	if got := sum("aclara_mtu_frames_total{"); got != printed {
		t.Errorf("per-meter frames %v, printed frames %v", got, printed)
	}
	if !strings.Contains(text, "rtl_aclara_noise_floor_dbfs ") {
		t.Error("no noise floor")
	}
	t.Logf("%d frames; %d metric lines", int(printed), strings.Count(text, "\n"))

	// On a stream every line has a heard time, and where the meter sent a
	// time too, the age is exactly the difference between the two. Without
	// a meter time, an age is the whole seconds the meter sent.
	dated, counted := 0, 0
	sc := bufio.NewScanner(bytes.NewReader(out.Bytes()))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var r struct {
			Record string   `json:"record"`
			Heard  string   `json:"heard_time"`
			Meter  string   `json:"meter_time"`
			Age    *float64 `json:"meter_age_s"`
		}
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		if r.Record != "message" {
			continue
		}
		heard, err := time.Parse(time.RFC3339Nano, r.Heard)
		if err != nil {
			t.Fatalf("heard_time %q: %v", r.Heard, err)
		}
		if r.Meter == "" {
			if r.Age != nil {
				if *r.Age != math.Trunc(*r.Age) || *r.Age < 0 || *r.Age > 65535 {
					t.Errorf("age %v without a meter time: %s", *r.Age, sc.Text())
				}
				counted++
			}
			continue
		}
		meter, err := time.Parse(time.RFC3339, r.Meter)
		if err != nil {
			t.Fatalf("meter_time %q: %v", r.Meter, err)
		}
		if r.Age == nil || math.Abs(*r.Age-heard.Sub(meter).Seconds()) > 0.0005 {
			t.Errorf("age %v, but heard %s and meter %s", r.Age, r.Heard, r.Meter)
		}
		dated++
	}
	t.Logf("%d lines with all three times, %d with the meter's own count of seconds", dated, counted)
}

// Every reading message with a reading time and 0x3c in byte 11 is followed
// by its hours, oldest first, an hour apart, ending at the message's own
// reading, each reading up by that hour's usage. The same points are queued
// for pushing.
func TestHourLines(t *testing.T) {
	files := captures(t)
	var out bytes.Buffer
	enc := json.NewEncoder(&out) // both kinds of line to one place
	d := &decoder{fs: 250000, out: enc, hours: enc, push: lineproto.New("http://example.invalid/")}
	for _, f := range files {
		if err := d.file(f); err != nil {
			t.Fatal(err)
		}
	}
	type line struct {
		Record   string `json:"record"`
		MTUID    uint32 `json:"mtu_id"`
		Port     int    `json:"port"`
		Message  string `json:"message"`
		Reading  uint64 `json:"reading"`
		Meter    string `json:"meter_time"`
		Hex      string `json:"hex"`
		End      string `json:"end_time"`
		Usage    int    `json:"usage"`
		TimeFrom string `json:"time_from"`
	}
	var lines []line
	sc := bufio.NewScanner(bytes.NewReader(out.Bytes()))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var l line
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, l)
	}
	withHours, hours := 0, 0
	for i := 0; i < len(lines); i++ {
		m := lines[i]
		if m.Record != "message" {
			t.Fatalf("line %d: an hour without its message: %+v", i, m)
		}
		var hs []line
		for i+1 < len(lines) && lines[i+1].Record == "hour" {
			i++
			hs = append(hs, lines[i])
		}
		// In a file there is no heard time, so only dated messages can
		// have hours.
		want := m.Message == "reading" && m.Meter != "" && m.Hex[22:24] == "3c"
		if !want {
			if len(hs) != 0 {
				t.Errorf("%d hours after %+v", len(hs), m)
			}
			continue
		}
		if len(hs) != 11 {
			t.Errorf("%d hours after %+v", len(hs), m)
			continue
		}
		withHours++
		hours += len(hs)
		last := hs[10]
		if last.End != m.Meter || last.Reading != m.Reading {
			t.Errorf("newest hour %+v doesn't match message %+v", last, m)
		}
		for k, h := range hs {
			if h.MTUID != m.MTUID || h.Port != m.Port || h.TimeFrom != "meter_time" {
				t.Errorf("hour %+v under message %+v", h, m)
			}
			if k == 0 {
				continue
			}
			a, _ := time.Parse(time.RFC3339, hs[k-1].End)
			b, _ := time.Parse(time.RFC3339, h.End)
			if b.Sub(a) != time.Hour || h.Reading-hs[k-1].Reading != uint64(h.Usage) {
				t.Errorf("hours don't join up: %+v then %+v", hs[k-1], h)
			}
		}
	}
	t.Logf("%d messages with hours, %d hour lines", withHours, hours)

	// The pusher holds one line per hour line.
	var body string
	d.push.SetTransport(roundTrip(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		return &http.Response{StatusCode: 204, Body: io.NopCloser(strings.NewReader(""))}, nil
	}))
	if err := d.push.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(body, "\n"); got != hours {
		t.Errorf("%d points pushed, %d hour lines", got, hours)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// -o and -hours-out are separate: each alone gives only its own kind of line.
func TestOutputsAreSeparate(t *testing.T) {
	files := captures(t)
	kinds := func(d *decoder, out *bytes.Buffer) map[string]int {
		for _, f := range files {
			if err := d.file(f); err != nil {
				t.Fatal(err)
			}
		}
		n := map[string]int{}
		sc := bufio.NewScanner(out)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var l struct {
				Record string `json:"record"`
			}
			if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
				t.Fatal(err)
			}
			n[l.Record]++
		}
		return n
	}
	var a, b bytes.Buffer
	msgs := kinds(&decoder{fs: 250000, out: json.NewEncoder(&a)}, &a)
	hrs := kinds(&decoder{fs: 250000, hours: json.NewEncoder(&b)}, &b)
	t.Logf("-o alone: %v; -hours-out alone: %v", msgs, hrs)
	if len(msgs) != 1 || msgs["message"] == 0 {
		t.Errorf("-o alone gave %v", msgs)
	}
	if len(hrs) > 1 || (len(hrs) == 1 && hrs["hour"] == 0) {
		t.Errorf("-hours-out alone gave %v", hrs)
	}
}

// The version make sets wins; without it there is still something to print.
func TestBuildVersion(t *testing.T) {
	defer func(v string) { version = v }(version)
	version = "v1.2.3-4-gabcdef0-dirty"
	if got := buildVersion(); got != version {
		t.Errorf("got %q", got)
	}
	version = ""
	if got := buildVersion(); got == "" {
		t.Error("empty version")
	}
}

// Likewise the revision: make's wins, and it is never empty.
func TestBuildRevision(t *testing.T) {
	defer func(v string) { revision = v }(revision)
	revision = "3f2c9a1"
	if got := buildRevision(); got != revision {
		t.Errorf("got %q", got)
	}
	revision = ""
	if got := buildRevision(); got == "" {
		t.Error("empty revision")
	}
}

// Without -o nothing is written, but the metrics still count.
func TestNoOutput(t *testing.T) {
	files := captures(t)
	d := &decoder{fs: 250000, m: metrics.New("dev", "test")}
	for _, f := range files {
		if err := d.file(f); err != nil {
			t.Fatal(err)
		}
	}
	var b strings.Builder
	if _, err := d.m.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	if d.frames == 0 || !strings.Contains(b.String(), fmt.Sprintf(`rtl_aclara_bursts_total{result="decoded"} %d`, d.frames)) {
		t.Errorf("%d frames decoded, metrics:\n%s", d.frames, b.String())
	}
}

func TestOpenOutput(t *testing.T) {
	if w, err := openOutput(""); w != nil || err != nil {
		t.Errorf("no destination: got %v, %v", w, err)
	}
	for _, dest := range []string{"-", "stdout"} {
		if w, err := openOutput(dest); w != os.Stdout || err != nil {
			t.Errorf("%q: got %v, %v", dest, w, err)
		}
	}
	// A file is appended to, not replaced.
	path := filepath.Join(t.TempDir(), "out.jsonl")
	for i := 0; i < 2; i++ {
		w, err := openOutput(path)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(w, "line")
		w.(io.Closer).Close()
	}
	if got, _ := os.ReadFile(path); string(got) != "line\nline\n" {
		t.Errorf("file holds %q", got)
	}
	if _, err := openOutput(filepath.Join(t.TempDir(), "missing", "out.jsonl")); err == nil {
		t.Error("no error for a file that can't be created")
	}
}
