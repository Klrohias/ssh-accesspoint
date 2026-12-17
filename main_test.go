package main

import (
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestTunnel(t *testing.T) {
	key := func(name string) ssh.Signer {
		s, err := hostKey(filepath.Join(t.TempDir(), name))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	host, user := key("host"), key("user")
	data := fmt.Sprintf("[[users]]\nusername='alice'\npublic_key='%s'\n", strings.TrimSpace(string(ssh.MarshalAuthorizedKey(user.PublicKey()))))
	cfg, err := serverConfig([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	cfg.AddHostKey(host)
	listen := func() net.Listener {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	l := listen()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go serve(c, cfg)
		}
	}()
	login := func(name string, k ssh.Signer) (*ssh.Client, error) {
		return ssh.Dial("tcp", l.Addr().String(), &ssh.ClientConfig{User: name, Auth: []ssh.AuthMethod{ssh.PublicKeys(k)}, HostKeyCallback: ssh.FixedHostKey(host.PublicKey()), Timeout: 3 * time.Second})
	}
	if _, err := login("bob", user); err == nil {
		t.Fatal("accepted unknown user")
	}
	if _, err := login("alice", host); err == nil {
		t.Fatal("accepted wrong key")
	}
	c, err := login("alice", user)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.NewSession(); err == nil {
		t.Fatal("accepted session")
	}
	if _, err := c.Listen("tcp", "127.0.0.1:0"); err == nil {
		t.Fatal("accepted reverse forward")
	}
	target := listen()
	go func() {
		s, err := target.Accept()
		if err != nil {
			return
		}
		defer s.Close()
		b, _ := io.ReadAll(s)
		s.Write(append([]byte("reply:"), b...))
	}()
	conn, err := c.Dial("tcp", target.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "hello"); err != nil {
		t.Fatal(err)
	}
	if err := conn.(ssh.Channel).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(conn)
	if err != nil || string(b) != "reply:hello" {
		t.Fatalf("%q %v", b, err)
	}
}
