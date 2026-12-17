package main

import (
	"bytes"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

type traffic struct {
	up, down atomic.Uint64
	active   atomic.Int64
}

type meter struct {
	dst   io.Writer
	count *atomic.Uint64
}

func (m meter) Write(p []byte) (int, error) {
	n, err := m.dst.Write(p)
	m.count.Add(uint64(n))
	return n, err
}

func quantity(n float64) string {
	units := [...]string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	i := 0
	for n >= 1024 && i < len(units)-1 {
		n /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f B", n)
	}
	return fmt.Sprintf("%.2f %s", n, units[i])
}

// A shell request starts only the built-in display. No process or PTY is created.
func dashboard(ch ssh.NewChannel, t *traffic) {
	s, requests, err := ch.Accept()
	if err != nil {
		return
	}
	defer s.Close()
	pty := false
	for req := range requests {
		switch req.Type {
		case "pty-req":
			req.Reply(!pty, nil)
			pty = true
		case "shell":
			if !pty || len(req.Payload) != 0 {
				req.Reply(false, nil)
				return
			}
			req.Reply(true, nil)
			go ssh.DiscardRequests(requests)
			display(s, t)
			return
		default:
			req.Reply(false, nil)
		}
	}
}

func display(s ssh.Channel, t *traffic) {
	quit := make(chan struct{})
	go func() {
		defer close(quit)
		buf := make([]byte, 256)
		for {
			n, err := s.Read(buf)
			if err != nil || bytes.ContainsAny(buf[:n], "qQ\x03\x04") {
				return
			}
		}
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	prev := time.Now()
	up, down := t.up.Load(), t.down.Load()
	upRate, downRate := "--", "--"
	for {
		_, err := fmt.Fprintf(s, "\x1b[H\x1b[2JSSH Accesspoint    |    Active TCP: %d\r\n\r\n%-12s%16s%18s\r\n%-12s%16s%18s\r\n%-12s%16s%18s\r\n\r\nTotal: %s    [q] Quit\r\n", t.active.Load(), "Direction", "Transferred", "Rate", "Upload", quantity(float64(up)), upRate, "Download", quantity(float64(down)), downRate, quantity(float64(up)+float64(down)))
		if err != nil {
			return
		}
		select {
		case <-quit:
			s.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			return
		case <-ticker.C:
			now := time.Now()
			seconds := now.Sub(prev).Seconds()
			u, d := t.up.Load(), t.down.Load()
			upRate = quantity(float64(u-up)/seconds) + "/s"
			downRate = quantity(float64(d-down)/seconds) + "/s"
			up, down, prev = u, d, now
		}
	}
}
