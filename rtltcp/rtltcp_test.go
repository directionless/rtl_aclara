package rtltcp

import (
	"bytes"
	"io"
	"net"
	"testing"
)

// A stand-in for rtl_tcp on an in-memory connection: it sends the greeting,
// collects the commands, then streams some samples.
func TestClient(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	samples := []byte{127, 128, 130, 125}
	got := make(chan []byte, 1)
	go func() {
		defer server.Close()
		if _, err := server.Write([]byte{'R', 'T', 'L', '0', 0, 0, 0, 5, 0, 0, 0, 29}); err != nil {
			t.Errorf("greeting: %v", err)
		}
		cmds := make([]byte, 20)
		if _, err := io.ReadFull(server, cmds); err != nil {
			t.Errorf("commands: %v", err)
		}
		got <- cmds
		if _, err := server.Write(samples); err != nil {
			t.Errorf("samples: %v", err)
		}
	}()

	c, err := New(client)
	if err != nil {
		t.Fatal(err)
	}
	if c.TunerType != 5 || c.GainCount != 29 {
		t.Errorf("tuner %d, gains %d", c.TunerType, c.GainCount)
	}
	if err := c.SetSampleRate(250000); err != nil {
		t.Fatal(err)
	}
	if err := c.SetFrequency(467362500); err != nil {
		t.Fatal(err)
	}
	if err := c.SetGain(49.6); err != nil {
		t.Fatal(err)
	}
	want := []byte{
		0x02, 0x00, 0x03, 0xd0, 0x90, // 250000
		0x01, 0x1b, 0xdb, 0x62, 0xc4, // 467362500
		0x03, 0x00, 0x00, 0x00, 0x01, // manual gain
		0x04, 0x00, 0x00, 0x01, 0xf0, // 496 tenths of a dB
	}
	if cmds := <-got; !bytes.Equal(cmds, want) {
		t.Errorf("commands % x, want % x", cmds, want)
	}
	buf := make([]byte, len(samples))
	if _, err := io.ReadFull(c, buf); err != nil || !bytes.Equal(buf, samples) {
		t.Errorf("samples % x, err %v", buf, err)
	}
}

func TestNotRTLTCP(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	go func() {
		defer server.Close()
		if _, err := server.Write([]byte("HTTP/1.1 400")); err != nil {
			t.Errorf("greeting: %v", err)
		}
	}()
	if _, err := New(client); err == nil {
		t.Error("accepted a greeting that isn't rtl_tcp's")
	}
}
