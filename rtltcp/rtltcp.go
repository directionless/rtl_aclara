// Package rtltcp is a small client for rtl_tcp, the sample server that ships
// with rtl-sdr.
//
// The protocol, from rtl-sdr's src/rtl_tcp.c: on connect the server sends 12
// bytes ("RTL0", tuner type, gain count; the numbers big-endian) and then
// streams interleaved unsigned 8-bit I and Q. The client sends 5-byte
// commands: one command byte and a big-endian 32-bit parameter.
package rtltcp

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"time"
)

// Command bytes, as in rtl_tcp.c.
const (
	cmdFrequency  = 0x01 // Hz
	cmdSampleRate = 0x02 // samples per second
	cmdGainMode   = 0x03 // 0 automatic, 1 manual
	cmdGain       = 0x04 // tenths of a dB
)

// Client is a connection to rtl_tcp. Read returns the sample stream.
type Client struct {
	conn      net.Conn
	TunerType uint32
	GainCount uint32
}

// Dial connects to rtl_tcp at addr (host:port).
func Dial(addr string) (*Client, error) {
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		return nil, err
	}
	c, err := New(conn)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return c, nil
}

// New reads rtl_tcp's greeting from an open connection.
func New(conn net.Conn) (*Client, error) {
	var hdr [12]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return nil, fmt.Errorf("reading the rtl_tcp greeting: %w", err)
	}
	if string(hdr[:4]) != "RTL0" {
		return nil, fmt.Errorf("not an rtl_tcp server: greeting starts %q", hdr[:4])
	}
	return &Client{
		conn:      conn,
		TunerType: binary.BigEndian.Uint32(hdr[4:8]),
		GainCount: binary.BigEndian.Uint32(hdr[8:12]),
	}, nil
}

func (c *Client) command(cmd byte, param uint32) error {
	var b [5]byte
	b[0] = cmd
	binary.BigEndian.PutUint32(b[1:], param)
	_, err := c.conn.Write(b[:])
	return err
}

// SetFrequency tunes to hz.
func (c *Client) SetFrequency(hz uint32) error { return c.command(cmdFrequency, hz) }

// SetSampleRate sets the sample rate in samples per second.
func (c *Client) SetSampleRate(rate uint32) error { return c.command(cmdSampleRate, rate) }

// SetAutoGain hands the tuner gain to the tuner.
func (c *Client) SetAutoGain() error { return c.command(cmdGainMode, 0) }

// SetGain sets a fixed tuner gain in dB.
func (c *Client) SetGain(db float64) error {
	if err := c.command(cmdGainMode, 1); err != nil {
		return err
	}
	return c.command(cmdGain, uint32(db*10+.5))
}

// Read reads samples: interleaved unsigned 8-bit I and Q.
func (c *Client) Read(p []byte) (int, error) { return c.conn.Read(p) }

// Close closes the connection.
func (c *Client) Close() error { return c.conn.Close() }
