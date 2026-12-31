// Command pfbridge carries Magpie's pf-v5 stdio protocol over one mutually
// authenticated TLS connection per helper. It never accepts a command or path.
package main

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const modelHash = "80efc1803eda7c095a79741d2008c07e2e0a57b01bac8825fbeb448fd097998c"
const exeHash = "657d3f5b5d11e580872c34edc9da120492852925f9681f7ef5867cdfba01628e"
const version = "0.1.0-beta.1"
const port = ":18439"

func validArgs(a []string) bool {
	return len(a) == 1 && a[0] == "privacy-filter-q8-"+modelHash[:12]+".gguf"
}
func checked(path, want string) bool {
	f, e := os.Open(path)
	if e != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	_, e = io.Copy(h, f)
	return e == nil && fmt.Sprintf("%x", h.Sum(nil)) == want
}
func credentials(dir string, host bool) (*tls.Config, error) {
	own, peer := "client", "server"
	if host {
		own, peer = peer, own
	}
	pair, e := tls.LoadX509KeyPair(filepath.Join(dir, own+".crt"), filepath.Join(dir, own+".key"))
	if e != nil {
		return nil, e
	}
	pem, e := os.ReadFile(filepath.Join(dir, peer+".crt"))
	if e != nil {
		return nil, e
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("invalid peer certificate")
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{pair}}
	if host {
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		cfg.ClientCAs = roots
	} else {
		cfg.RootCAs = roots
		cfg.ServerName = "host.docker.internal"
	}
	return cfg, nil
}
func serve(c *tls.Conn, idle time.Duration, start func() (engine, error)) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(4 * time.Second))
	if c.Handshake() != nil {
		return
	}
	c.SetDeadline(time.Time{})
	session(c, idle, start)
}
func host(dir string) error {
	if err := refresh(dir); err != nil {
		return err
	}
	cfg, e := credentials(dir, true)
	if e != nil {
		return e
	}
	exe := filepath.Join(dir, "win", "pf-serve-vulkan.exe")
	model := filepath.Join(dir, "model.gguf")
	if !checked(exe, exeHash) || !checked(model, modelHash) {
		return fmt.Errorf("pf-v5 file mismatch")
	}
	l, e := net.Listen("tcp4", "127.0.0.1"+port)
	if e != nil {
		return e
	}
	defer l.Close()
	release, err := hostGuard()
	if err != nil {
		return err
	}
	defer release()
	fmt.Fprintln(os.Stderr, "ready")
	return acceptSessions(l.(*net.TCPListener), dir, cfg, defaultIdle, func() (engine, error) { return loadEngine(exe, model) })
}

const maxSessions = 8

func acceptSessions(l *net.TCPListener, dir string, cfg *tls.Config, idle time.Duration, load func() (engine, error)) error {
	sessions := make(chan struct{}, maxSessions)
	start := exclusiveStart(load)
	next := time.Now().Add(24 * time.Hour)
	for {
		if !time.Now().Before(next) {
			if err := refresh(dir); err != nil {
				return err
			}
			var e error
			cfg, e = credentials(dir, true)
			if e != nil {
				return e
			}
			next = time.Now().Add(24 * time.Hour)
		}
		l.SetDeadline(next)
		c, e := l.Accept()
		if os.IsTimeout(e) {
			continue
		}
		if e != nil {
			return e
		}
		select {
		case sessions <- struct{}{}:
			go func(conn *tls.Conn) {
				defer func() { <-sessions }()
				serve(conn, idle, start)
			}(tls.Server(c, cfg))
		default:
			c.Close()
		}
	}
}
func run() error {
	if runtime.GOOS == "windows" && len(os.Args) == 3 && os.Args[1] == "host" {
		dir, e := filepath.Abs(os.Args[2])
		if e != nil {
			return e
		}
		return host(dir)
	}
	if runtime.GOOS == "windows" {
		return manage(os.Args[1:])
	}
	if !validArgs(os.Args[1:]) {
		return fmt.Errorf("unsupported pf-v5 invocation")
	}
	cfg, e := credentials("/run/pfbridge", false)
	if e != nil {
		return e
	}
	c, e := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp4", "host.docker.internal"+port, cfg)
	if e != nil {
		return e
	}
	defer c.Close()
	go func() { io.Copy(c, os.Stdin); c.Close() }()
	_, e = io.Copy(os.Stdout, c)
	return e
}
func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
