package metrics

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/directionless/rtl_aclara/frame"
)

// The data here is made up.
func filled() *Registry {
	r := New("v0.3.1", "3f2c9a1")
	at := time.Date(2026, 1, 2, 3, 4, 5, 500e6, time.UTC)
	r.now = func() time.Time { return at }

	r.Stream(500000, -16.2, true)
	r.Burst(Decoded)
	r.Burst(Decoded)
	r.Burst(Decoded)
	r.Burst(BadCRC)

	meterTime := time.Date(2026, 1, 1, 21, 0, 0, 0, time.UTC)
	reading := frame.Frame{MTUID: 12345678, Message: frame.Reading, Port: 1, Reading: 123456, MeterTime: meterTime}
	r.Meter(reading, at.Add(-6*time.Hour), -3.5)
	// Six hours on: the meter says 03:00 and we hear it at 03:04:05.5.
	reading.Reading, reading.MeterTime = 123460, meterTime.Add(6*time.Hour)
	r.Meter(reading, at, -4)
	// A second register on the same MTU, with no date or age, a minute later.
	r.Meter(frame.Frame{MTUID: 12345678, Message: frame.Reading, Port: 2, Reading: 770}, at.Add(time.Minute), -4)
	// Another MTU that sends a count of seconds instead of a date.
	r.Meter(frame.Frame{MTUID: 87654321, Message: frame.Reading, Port: 1, Reading: 42, MeterAge: 6194 * time.Second, HasMeterAge: true}, at, -9)
	r.Meter(frame.Frame{MTUID: 12345678, Message: frame.Short}, at.Add(2*time.Minute), -2.5)
	r.now = func() time.Time { return at.Add(3 * time.Minute) }
	r.Push(22, false)
	r.now = func() time.Time { return at.Add(4 * time.Minute) }
	r.Push(0, true) // failed, so the push activity stays at the last success
	return r
}

func TestWriteTo(t *testing.T) {
	var b strings.Builder
	if _, err := filled().WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	for _, want := range []string{
		"# TYPE service_build_info gauge\n" +
			fmt.Sprintf(`service_build_info{goarch=%q,goos=%q,goversion=%q,revision="3f2c9a1",version="v0.3.1"} 1`, runtime.GOARCH, runtime.GOOS, runtime.Version()) + "\n",
		"# TYPE service_last_activity_timestamp_seconds gauge\n" +
			`service_last_activity_timestamp_seconds{activity="decode"} 1.7673230455e+09` + "\n" +
			`service_last_activity_timestamp_seconds{activity="push"} 1.7673232255e+09` + "\n",
		"# TYPE rtl_aclara_samples_total counter\nrtl_aclara_samples_total 500000\n",
		"rtl_aclara_noise_floor_dbfs -16.2\n",
		"# TYPE rtl_aclara_bursts_total counter\n" +
			`rtl_aclara_bursts_total{result="bad_crc"} 1` + "\n" +
			`rtl_aclara_bursts_total{result="decoded"} 3` + "\n" +
			`rtl_aclara_bursts_total{result="no_modulation"} 0` + "\n" +
			`rtl_aclara_bursts_total{result="no_sync"} 0` + "\n",
		"rtl_aclara_last_frame_timestamp_seconds 1.7673230455e+09\n",
		"# TYPE rtl_aclara_push_points_total counter\nrtl_aclara_push_points_total 22\n",
		"# TYPE rtl_aclara_push_failures_total counter\nrtl_aclara_push_failures_total 1\n",
		"# TYPE aclara_mtu_reading gauge\n" +
			`aclara_mtu_reading{mtu_id="12345678",port="1"} 123460` + "\n" +
			`aclara_mtu_reading{mtu_id="12345678",port="2"} 770` + "\n" +
			`aclara_mtu_reading{mtu_id="87654321",port="1"} 42` + "\n",
		"# TYPE aclara_mtu_reading_heard_timestamp_seconds gauge\n" +
			`aclara_mtu_reading_heard_timestamp_seconds{mtu_id="12345678",port="1"} 1.7673230455e+09` + "\n" +
			`aclara_mtu_reading_heard_timestamp_seconds{mtu_id="12345678",port="2"} 1.7673231055e+09` + "\n" +
			`aclara_mtu_reading_heard_timestamp_seconds{mtu_id="87654321",port="1"} 1.7673230455e+09` + "\n",
		// The second port sent neither a date nor an age. The other MTU sent
		// an age, so it has that but no meter time.
		"# TYPE aclara_mtu_reading_meter_timestamp_seconds gauge\n" +
			`aclara_mtu_reading_meter_timestamp_seconds{mtu_id="12345678",port="1"} 1.7673228e+09` + "\n" +
			"# HELP",
		"# TYPE aclara_mtu_reading_meter_age_seconds gauge\n" +
			`aclara_mtu_reading_meter_age_seconds{mtu_id="12345678",port="1"} 245.5` + "\n" +
			`aclara_mtu_reading_meter_age_seconds{mtu_id="87654321",port="1"} 6194` + "\n" +
			"# HELP",
		`aclara_mtu_last_seen_timestamp_seconds{mtu_id="12345678"} 1.7673231655e+09` + "\n",
		`aclara_mtu_frames_total{mtu_id="12345678",message="reading"} 3` + "\n" +
			`aclara_mtu_frames_total{mtu_id="12345678",message="short"} 1` + "\n",
		// The short message came last, so the level is its level.
		`aclara_mtu_level_dbfs{mtu_id="12345678"} -2.5` + "\n",
		"# TYPE go_goroutines gauge\ngo_goroutines ",
		"# TYPE process_start_time_seconds gauge\nprocess_start_time_seconds ",
		"# TYPE process_cpu_seconds_total counter\nprocess_cpu_seconds_total ",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks:\n%s", want)
		}
	}
	if t.Failed() {
		t.Logf("output:\n%s", got)
	}
}

// Before anything is heard there are no per-meter lines and no noise floor,
// but the burst counters already exist at zero.
func TestEmpty(t *testing.T) {
	var b strings.Builder
	if _, err := New("v0.3.1", "3f2c9a1").WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	if strings.Contains(got, "aclara_mtu_") || strings.Contains(got, "rtl_aclara_noise_floor_dbfs") || strings.Contains(got, "rtl_aclara_push_") {
		t.Errorf("unexpected lines:\n%s", got)
	}
	if !strings.Contains(got, `rtl_aclara_bursts_total{result="decoded"} 0`) {
		t.Errorf("no zero burst counter:\n%s", got)
	}
	// Nothing has succeeded yet, so there is no activity series (a 0 would
	// read as 1970), but the build info is there.
	if strings.Contains(got, "service_last_activity_timestamp_seconds{") {
		t.Errorf("activity before any success:\n%s", got)
	}
	if !strings.Contains(got, `service_build_info{`) {
		t.Errorf("no build info:\n%s", got)
	}
}

// A push that fails isn't activity; a successful one with nothing to send is.
func TestPushActivity(t *testing.T) {
	r := New("dev", "unknown")
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r.now = func() time.Time { return at }
	r.Push(0, true)
	var b strings.Builder
	if _, err := r.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), `activity="push"`) {
		t.Errorf("a failed push set the activity:\n%s", b.String())
	}
	r.Push(0, false)
	b.Reset()
	if _, err := r.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `service_last_activity_timestamp_seconds{activity="push"} 1.767323045e+09`) {
		t.Errorf("an empty successful push didn't set the activity:\n%s", b.String())
	}
}

func TestServeHTTP(t *testing.T) {
	w := httptest.NewRecorder()
	filled().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain; version=0.0.4") {
		t.Errorf("content type %q", ct)
	}
	if !strings.Contains(w.Body.String(), "aclara_mtu_reading") {
		t.Error("no metrics in the body")
	}
}

// A nil Registry is what the program uses when metrics are off.
func TestNil(t *testing.T) {
	var r *Registry
	r.Stream(1, 0, false)
	r.Burst(Decoded)
	r.Meter(frame.Frame{}, time.Time{}, 0)
	r.Push(1, false)
}
