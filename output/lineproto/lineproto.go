// Package lineproto pushes each hour of a meter's history as a point in
// InfluxDB line protocol, with the hour's own time on it.
//
// A scraped metric can only say what a value is now. The hours in a reading
// message are up to eleven hours old, so they have to be pushed. Line
// protocol is accepted by InfluxDB, by VictoriaMetrics (at /write) and by
// Telegraf.
//
// Each message repeats five hours that the message before it carried. They
// are pushed again, with the same time and the same values, which those
// stores take as the same point.
package lineproto

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/directionless/rtl_aclara/frame"
)

// Measurement is the measurement name. VictoriaMetrics joins it to the field
// names, giving aclara_mtu_hourly_reading and aclara_mtu_hourly_usage.
const Measurement = "aclara_mtu_hourly"

// maxPending is how many points are kept while the server can't be reached.
// Beyond that the oldest are dropped.
const maxPending = 100000

// Pusher collects points and sends them. All methods are safe to call on a
// nil Pusher, where they do nothing, and from several goroutines.
type Pusher struct {
	url    string
	client *http.Client

	// Report, if set, is told after every flush how many points went and
	// whether it failed. A flush with nothing to send reports 0 and no
	// failure: there was nothing to push, so pushing is keeping up.
	Report func(sent int, failed bool)
	// Logf, if set, is told when pushing starts to fail and when it works
	// again.
	Logf func(format string, args ...any)

	mu      sync.Mutex
	pending []string
	failing bool
}

// New returns a Pusher that posts to url, for example
// http://127.0.0.1:8428/write.
func New(url string) *Pusher {
	return &Pusher{url: url, client: &http.Client{Timeout: 10 * time.Second}}
}

// SetTransport replaces how requests are sent. Tests use it to do without a
// network.
func (p *Pusher) SetTransport(t http.RoundTripper) { p.client.Transport = t }

// Line returns one hour as a line: tags mtu_id and port, integer fields
// reading and usage, and the hour's end as the time, in nanoseconds.
func Line(mtuID uint32, port int, h frame.Hour) string {
	return fmt.Sprintf("%s,mtu_id=%d,port=%d reading=%di,usage=%di %d", Measurement, mtuID, port, h.Reading, h.Usage, h.End.UnixNano())
}

// Add queues the hours of one register for the next Flush.
func (p *Pusher) Add(mtuID uint32, port int, hours []frame.Hour) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, h := range hours {
		p.pending = append(p.pending, Line(mtuID, port, h))
	}
	if over := len(p.pending) - maxPending; over > 0 {
		p.pending = append([]string(nil), p.pending[over:]...)
	}
}

// Flush sends everything queued. If that fails the points stay queued for
// the next Flush.
func (p *Pusher) Flush() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	batch := p.pending
	p.pending = nil
	p.mu.Unlock()
	if len(batch) == 0 {
		if p.Report != nil {
			p.Report(0, false)
		}
		return nil
	}

	err := p.post(strings.Join(batch, "\n") + "\n")

	p.mu.Lock()
	if err != nil {
		p.pending = append(batch, p.pending...)
	}
	changed := p.failing != (err != nil)
	p.failing = err != nil
	p.mu.Unlock()

	if p.Report != nil {
		if err != nil {
			p.Report(0, true)
		} else {
			p.Report(len(batch), false)
		}
	}
	if changed && p.Logf != nil {
		if err != nil {
			p.Logf("push: %v; keeping the points to try again", err)
		} else {
			p.Logf("push: working again, sent %d points", len(batch))
		}
	}
	return err
}

func (p *Pusher) post(body string) error {
	// The client's timeout bounds the request.
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, p.url, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s answered %s", p.url, resp.Status)
	}
	return nil
}

// Run flushes every interval, for ever.
func (p *Pusher) Run(interval time.Duration) {
	for range time.Tick(interval) {
		p.Flush()
	}
}
