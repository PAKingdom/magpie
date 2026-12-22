package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func provisionRead(t *testing.T, dir, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func verifyBridgeTLS(t *testing.T, dir string, now time.Time) time.Time {
	t.Helper()
	host, err := credentials(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	client, err := credentials(filepath.Join(dir, "client"), false)
	if err != nil {
		t.Fatal(err)
	}
	host.Time = func() time.Time { return now }
	client.Time = host.Time
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	a.SetDeadline(time.Now().Add(5 * time.Second))
	b.SetDeadline(time.Now().Add(5 * time.Second))
	done := make(chan error, 1)
	go func() { done <- tls.Server(a, host).Handshake() }()
	if err := tls.Client(b, client).Handshake(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(host.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return cert.NotAfter
}

func TestConcurrentBridgeTLS(t *testing.T) {
	dir := t.TempDir()
	if err := bridgeTLS(dir, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	server, err := credentials(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	client, err := credentials(filepath.Join(dir, "client"), false)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	workers := make(chan *fakeEngine, 4)
	entered, release := make(chan struct{}), make(chan struct{})
	var attempts atomic.Int32
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	go acceptSessions(l, dir, server, 500*time.Millisecond, func() (engine, error) {
		w := &fakeEngine{closed: make(chan struct{})}
		if attempts.Add(1) == 2 {
			w.entered = entered
			w.release = release
		}
		workers <- w
		return w, nil
	})
	dial := func() *tls.Conn {
		t.Helper()
		c, err := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp4", l.Addr().String(), client)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	expect := func(c net.Conn, want string) {
		t.Helper()
		c.SetDeadline(time.Now().Add(2 * time.Second))
		b := make([]byte, len(want))
		if _, err := io.ReadFull(c, b); err != nil || string(b) != want {
			t.Fatalf("got %q, %v, want %q", b, err, want)
		}
	}
	first := dial()
	expect(first, "ready\n")
	select {
	case <-(<-workers).closed:
	case <-time.After(2 * time.Second):
		t.Fatal("worker stayed loaded")
	}
	second := dial()
	expect(second, "ready\n")
	if _, err := second.Write(make([]byte, 4)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("second inference did not start")
	}
	busy := dial()
	busy.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := busy.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("busy session should close immediately, got %v", err)
	}
	unblock()
	expect(second, "ok")
	second.Close()
	select {
	case <-(<-workers).closed:
	case <-time.After(2 * time.Second):
		t.Fatal("worker stayed loaded after disconnect")
	}
	first.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := first.Write(make([]byte, 4)); err != nil {
		t.Fatal(err)
	}
	expect(first, "ok")
}

func TestManagedBridgeTLS(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	if err := bridgeTLS(dir, now, true); err != nil {
		t.Fatal(err)
	}
	expiry := verifyBridgeTLS(t, dir, now)
	if _, err := os.Stat(filepath.Join(dir, "client", "server.key")); !os.IsNotExist(err) {
		t.Fatal("server key exposed")
	}
	old := provisionRead(t, dir, "server.crt")
	if err := renew(dir); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(old, provisionRead(t, dir, "server.crt")) {
		t.Fatal("premature renewal")
	}
	if err := bridgeTLS(dir, expiry.Add(-24*time.Hour), false); err != nil {
		t.Fatal(err)
	}
	if !verifyBridgeTLS(t, dir, expiry.Add(time.Hour)).After(expiry) {
		t.Fatal("renewal failed")
	}
	for _, name := range []string{"server.crt", "client.crt"} {
		if !bytes.Equal(provisionRead(t, dir, name), provisionRead(t, dir, "client/"+name)) {
			t.Fatal("peer mismatch")
		}
	}
}
