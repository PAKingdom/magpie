package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"
)

type fakeEngine struct {
	closed  chan struct{}
	delay   time.Duration
	entered chan struct{}
	release chan struct{}
}

func (f *fakeEngine) close()        { close(f.closed) }
func (f *fakeEngine) hello() []byte { return []byte("ready\n") }
func (f *fakeEngine) infer(dst io.Writer, n uint32, data []byte) error {
	if f.entered != nil {
		close(f.entered)
		<-f.release
	}
	time.Sleep(f.delay)
	select {
	case <-f.closed:
		return io.ErrClosedPipe
	default:
	}
	_, e := dst.Write([]byte("ok"))
	return e
}
func TestIdleReload(t *testing.T) {
	if defaultIdle != 60*time.Second {
		t.Fatal(defaultIdle)
	}
	a, b := net.Pipe()
	defer b.Close()
	b.SetDeadline(time.Now().Add(3 * time.Second))
	workers := make(chan *fakeEngine, 3)
	go func() {
		defer a.Close()
		session(a, 80*time.Millisecond, func() (engine, error) {
			w := &fakeEngine{closed: make(chan struct{}), delay: 160 * time.Millisecond}
			workers <- w
			return w, nil
		})
	}()
	expect := func(v string) {
		buf := make([]byte, len(v))
		if _, e := io.ReadFull(b, buf); e != nil || string(buf) != v {
			t.Fatalf("%q %v", buf, e)
		}
	}
	expect("ready\n")
	w := <-workers
	for i := 0; i < 2; i++ {
		if _, e := b.Write([]byte{1, 0, 0, 0, 1, 0, 0, 0, 65}); e != nil {
			t.Fatal(e)
		}
		expect("ok")
		if i > 0 {
			w = <-workers
		}
		select {
		case <-w.closed:
		case <-time.After(time.Second):
			t.Fatal("idle worker stayed loaded")
		}
	}
}
func TestResponseBoundaries(t *testing.T) {
	for _, v := range [][]byte{{0, 0, 0, 0, 1, 0, 0, 0}, {1, 0, 0, 0, 255, 255, 255, 255}, {2, 0, 0, 0}} {
		if relayReply(io.Discard, bytes.NewReader(v), 1) == nil {
			t.Fatal("invalid frame accepted")
		}
	}
	var b bytes.Buffer
	for _, x := range []uint32{0, 1, 0, 1, 0} {
		binary.Write(&b, binary.LittleEndian, x)
	}
	b.WriteByte(0)
	binary.Write(&b, binary.LittleEndian, uint32(0))
	b.WriteString("next")
	if e := relayReply(io.Discard, &b, 2); e != nil || b.String() != "next" {
		t.Fatal(e, b.String())
	}
}
func TestWorkerModelPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "中文 profile")
	exe := filepath.Join(dir, "win", "pf-serve-vulkan.exe")
	cmd := workerCommand(context.Background(), exe, filepath.Join(dir, "model.gguf"))
	if cmd.Dir != dir || len(cmd.Args) != 2 || cmd.Args[1] != "model.gguf" || cmd.Path != exe {
		t.Fatalf("wrong working directory or argv: %q %q", cmd.Dir, cmd.Args)
	}
}
