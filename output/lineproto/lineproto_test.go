package lineproto

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/directionless/rtl_aclara/frame"
)

// server stands in for the HTTP server: it records request bodies, and
// fails while down is set.
type server struct {
	bodies []string
	down   bool
	status int
}

func (s *server) RoundTrip(r *http.Request) (*http.Response, error) {
	if s.down {
		return nil, errors.New("connection refused")
	}
	b, _ := io.ReadAll(r.Body)
	s.bodies = append(s.bodies, string(b))
	status := s.status
	if status == 0 {
		status = 204
	}
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(strings.NewReader(""))}, nil
}

// The data here is made up.
var hours = []frame.Hour{
	{End: time.Date(2026, 8, 9, 2, 0, 0, 0, time.UTC), Usage: 2, Reading: 123455},
	{End: time.Date(2026, 8, 9, 3, 0, 0, 0, time.UTC), Usage: 1, Reading: 123456},
}

func pusher(s *server) *Pusher {
	p := New("http://example.invalid/write")
	p.SetTransport(s)
	return p
}

func TestLine(t *testing.T) {
	want := "aclara_mtu_hourly,mtu_id=12345678,port=1 reading=123456i,usage=1i 1786244400000000000"
	if got := Line(12345678, 1, hours[1]); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestFlush(t *testing.T) {
	s := &server{}
	p := pusher(s)
	var sent, failures, reports int
	p.Report = func(n int, failed bool) {
		reports++
		sent += n
		if failed {
			failures++
		}
	}
	if err := p.Flush(); err != nil || len(s.bodies) != 0 {
		t.Fatalf("an empty flush sent something: %v, %v", err, s.bodies)
	}
	// Nothing to send still counts as keeping up.
	if reports != 1 || sent != 0 || failures != 0 {
		t.Fatalf("empty flush reported %d times, %d sent, %d failures", reports, sent, failures)
	}
	p.Add(12345678, 1, hours)
	if err := p.Flush(); err != nil {
		t.Fatal(err)
	}
	want := Line(12345678, 1, hours[0]) + "\n" + Line(12345678, 1, hours[1]) + "\n"
	if len(s.bodies) != 1 || s.bodies[0] != want {
		t.Errorf("bodies %q", s.bodies)
	}
	if sent != 2 || failures != 0 {
		t.Errorf("reported %d sent, %d failures", sent, failures)
	}
}

// While the server is away the points wait, in order, and go when it is
// back.
func TestKeepsPointsWhileDown(t *testing.T) {
	s := &server{down: true}
	p := pusher(s)
	var logs []string
	p.Logf = func(format string, args ...any) { logs = append(logs, format) }
	failures := 0
	p.Report = func(n int, failed bool) {
		if failed {
			failures++
		}
	}
	p.Add(12345678, 1, hours[:1])
	if p.Flush() == nil {
		t.Fatal("no error while down")
	}
	p.Add(12345678, 1, hours[1:])
	if p.Flush() == nil {
		t.Fatal("no error while down")
	}
	s.down = false
	if err := p.Flush(); err != nil {
		t.Fatal(err)
	}
	want := Line(12345678, 1, hours[0]) + "\n" + Line(12345678, 1, hours[1]) + "\n"
	if len(s.bodies) != 1 || s.bodies[0] != want {
		t.Errorf("bodies %q", s.bodies)
	}
	// One line when it broke and one when it mended, not one per attempt.
	if len(logs) != 2 || failures != 2 {
		t.Errorf("%d log lines, %d failures", len(logs), failures)
	}
}

// An answer that isn't 2xx is a failure too.
func TestBadStatus(t *testing.T) {
	s := &server{status: 400}
	p := pusher(s)
	p.Add(12345678, 1, hours)
	if p.Flush() == nil {
		t.Error("no error on a 400")
	}
}

func TestNil(t *testing.T) {
	var p *Pusher
	p.Add(1, 1, hours)
	if err := p.Flush(); err != nil {
		t.Error(err)
	}
}
