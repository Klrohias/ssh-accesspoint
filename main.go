package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"golang.org/x/crypto/ssh"
)

func main() {
	config := flag.String("config", "config.toml", "users file")
	key := flag.String("host-key", "host_key", "persistent SSH host key")
	listen := flag.String("listen", ":2222", "SSH listen address")
	flag.Parse()
	data, err := os.ReadFile(*config)
	if err != nil {
		log.Fatal(err)
	}
	server, err := serverConfig(data)
	if err != nil {
		log.Fatal(err)
	}
	signer, err := hostKey(*key)
	if err != nil {
		log.Fatal(err)
	}
	server.AddHostKey(signer)
	l, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listening on %s, host key %s", l.Addr(), ssh.FingerprintSHA256(signer.PublicKey()))
	slots := make(chan struct{}, 128)
	for {
		c, err := l.Accept()
		if err != nil {
			log.Fatal(err)
		}
		select {
		case slots <- struct{}{}:
			go func() { defer func() { <-slots }(); serve(c, server) }()
		default:
			c.Close()
		}
	}
}

func hostKey(path string) (ssh.Signer, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		block, err := ssh.MarshalPrivateKey(private, "ssh-accesspoint")
		if err != nil {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, err
		}
		err = pem.Encode(f, block)
		closeErr := f.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		return ssh.NewSignerFromKey(private)
	}
	if err != nil {
		return nil, err
	}
	return ssh.ParsePrivateKey(data)
}

type server struct {
	*ssh.ServerConfig
	stats map[string]*traffic
}

func serverConfig(data []byte) (*server, error) {
	var cfg struct {
		Users []struct {
			Username  string `toml:"username"`
			PublicKey string `toml:"public_key"`
		} `toml:"users"`
	}
	if err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&cfg); err != nil {
		return nil, err
	}
	keys := map[string]ssh.PublicKey{}
	for i, u := range cfg.Users {
		name := strings.TrimSpace(u.Username)
		if name == "" || name != u.Username || keys[name] != nil {
			return nil, fmt.Errorf("users[%d]: invalid or duplicate username", i)
		}
		line := strings.TrimSpace(u.PublicKey)
		k, _, opts, rest, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil || len(opts) > 0 || len(rest) > 0 || strings.ContainsAny(line, "\r\n") {
			return nil, fmt.Errorf("users[%d]: expected one public key without options", i)
		}
		keys[name] = k
	}
	if len(keys) == 0 {
		return nil, errors.New("no users configured")
	}
	stats := make(map[string]*traffic)
	for name := range keys {
		stats[name] = new(traffic)
	}
	config := &ssh.ServerConfig{MaxAuthTries: 4, PublicKeyCallback: func(m ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if want := keys[m.User()]; want != nil && bytes.Equal(want.Marshal(), k.Marshal()) {
			return nil, nil
		}
		return nil, errors.New("unauthorized")
	}}
	return &server{config, stats}, nil
}

func serve(c net.Conn, cfg *server) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(15 * time.Second))
	conn, channels, requests, err := ssh.NewServerConn(c, cfg.ServerConfig)
	if err != nil {
		return
	}
	defer conn.Close()
	c.SetDeadline(time.Time{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ssh.DiscardRequests(requests)
	stats := cfg.stats[conn.User()]
	slots := make(chan struct{}, 64)
	for ch := range channels {
		if ch.ChannelType() != "direct-tcpip" && ch.ChannelType() != "session" {
			ch.Reject(ssh.UnknownChannelType, "unsupported channel")
			continue
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				if ch.ChannelType() == "session" {
					dashboard(ch, stats)
				} else {
					forward(ctx, ch, stats)
				}
			}()
		default:
			ch.Reject(ssh.ResourceShortage, "too many channels")
		}
	}
}

// RFC 4254 section 7.2. The origin address is supplied by the client.
type destination struct {
	Host       string
	Port       uint32
	Origin     string
	OriginPort uint32
}

func forward(ctx context.Context, ch ssh.NewChannel, stats *traffic) {
	var d destination
	if ssh.Unmarshal(ch.ExtraData(), &d) != nil || d.Host == "" || len(d.Host) > 255 || d.Port == 0 || d.Port > 65535 {
		ch.Reject(ssh.Prohibited, "invalid destination")
		return
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	target, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(d.Host, strconv.Itoa(int(d.Port))))
	if err != nil {
		ch.Reject(ssh.ConnectionFailed, "connection failed")
		return
	}
	defer target.Close()
	stop := context.AfterFunc(ctx, func() { target.Close() })
	defer stop()
	stream, reqs, err := ch.Accept()
	if err != nil {
		return
	}
	defer stream.Close()
	go ssh.DiscardRequests(reqs)
	stats.active.Add(1)
	defer stats.active.Add(-1)
	// Keep the response path open after a client sends EOF.
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := io.Copy(meter{target, &stats.up}, stream); err != nil {
			target.Close()
			return
		}
		target.(*net.TCPConn).CloseWrite()
	}()
	if _, err := io.Copy(meter{stream, &stats.down}, target); err != nil {
		return
	}
	stream.CloseWrite()
	<-done
}
