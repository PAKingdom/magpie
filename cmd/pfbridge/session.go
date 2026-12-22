package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/yetone/magpie/internal/proc"
)

const defaultIdle = 60 * time.Second
const maxFrame = 32 << 20

var badFrame = errors.New("invalid pf-v5 frame")

type engine interface {
	hello() []byte
	infer(io.Writer, uint32, []byte) error
	close()
}

type reservedEngine struct {
	engine
	slot chan struct{}
}

func (w *reservedEngine) close() {
	w.engine.close()
	<-w.slot
}

// Reserve the GPU only while loading or running a worker, including reloads.
func exclusiveStart(load func() (engine, error)) func() (engine, error) {
	slot := make(chan struct{}, 1)
	return func() (engine, error) {
		select {
		case slot <- struct{}{}:
		default:
			return nil, errors.New("GPU busy")
		}
		w, err := load()
		if err != nil {
			<-slot
			return nil, err
		}
		return &reservedEngine{w, slot}, nil
	}
}

// Only the gap before a new request counts as idle. Keep the TLS session
// open and consume subsequent startup banners locally so Magpie sees one.
func session(c net.Conn, idle time.Duration, start func() (engine, error)) error {
	w, e := start()
	if e != nil {
		return e
	}
	defer func() {
		if w != nil {
			w.close()
		}
	}()
	if _, e = c.Write(w.hello()); e != nil {
		return e
	}
	for {
		var hdr [4]byte
		c.SetReadDeadline(time.Now().Add(idle))
		_, e = io.ReadFull(c, hdr[:1])
		c.SetReadDeadline(time.Time{})
		if errors.Is(e, os.ErrDeadlineExceeded) {
			w.close()
			w = nil
			_, e = io.ReadFull(c, hdr[:1])
		}
		if e != nil {
			return e
		}
		c.SetDeadline(time.Now().Add(3 * time.Minute))
		if _, e = io.ReadFull(c, hdr[1:]); e != nil {
			return e
		}
		n := binary.LittleEndian.Uint32(hdr[:])
		if n > 65536 {
			return badFrame
		}
		var req bytes.Buffer
		req.Write(hdr[:])
		for range n {
			if _, e = io.ReadFull(c, hdr[:]); e != nil {
				return e
			}
			k := int64(binary.LittleEndian.Uint32(hdr[:]))
			if k+int64(req.Len())+4 > maxFrame {
				return badFrame
			}
			req.Write(hdr[:])
			if _, e = io.CopyN(&req, c, k); e != nil {
				return e
			}
		}
		if w == nil {
			w, e = start()
			if e != nil {
				return e
			}
		}
		if e = w.infer(c, n, req.Bytes()); e != nil {
			return e
		}
		c.SetDeadline(time.Time{})
	}
}
func relayReply(dst io.Writer, src io.Reader, n uint32) error {
	var reply bytes.Buffer
	r := io.TeeReader(io.LimitReader(src, maxFrame), &reply)
	var status uint32
	if e := binary.Read(r, binary.LittleEndian, &status); e != nil {
		return e
	}
	switch status {
	case 1:
		var size uint32
		if e := binary.Read(r, binary.LittleEndian, &size); e != nil || size > 1<<20 {
			return badFrame
		}
		if _, e := io.CopyN(io.Discard, r, int64(size)); e != nil {
			return e
		}
	case 0:
		for range n {
			var count uint32
			if e := binary.Read(r, binary.LittleEndian, &count); e != nil || count > maxFrame/13 {
				return badFrame
			}
			for range count {
				var span [13]byte
				if _, e := io.ReadFull(r, span[:]); e != nil {
					return e
				}
				if _, e := io.CopyN(io.Discard, r, int64(span[12])); e != nil {
					return e
				}
			}
		}
	default:
		return badFrame
	}
	_, e := reply.WriteTo(dst)
	return e
}

type child struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	banner []byte
}

func workerCommand(ctx context.Context, exe, model string) *exec.Cmd {
	// pf-v5 reads argv as ANSI on Windows. Pass only the ASCII model basename.
	cmd := proc.CommandContext(ctx, exe, filepath.Base(model))
	cmd.Dir = filepath.Dir(model)
	hideChild(cmd)
	return cmd
}
func loadEngine(exe, model string) (engine, error) {
	cmd := workerCommand(context.Background(), exe, model)
	in, e := cmd.StdinPipe()
	if e != nil {
		return nil, e
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		in.Close()
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		in.Close()
		out.Close()
		return nil, e
	}
	w := &child{cmd: cmd, in: in, out: bufio.NewReader(out)}
	timer := time.AfterFunc(time.Minute, func() { cmd.Process.Kill() })
	defer timer.Stop()
	line, e := w.out.ReadSlice('\n')
	var info struct {
		GPU bool `json:"gpu"`
	}
	if e != nil || json.Unmarshal(line, &info) != nil || !info.GPU {
		w.close()
		return nil, errors.New("Vulkan unavailable")
	}
	w.banner = bytes.Clone(line)
	return w, nil
}
func (w *child) hello() []byte { return w.banner }
func (w *child) close()        { w.in.Close(); w.cmd.Process.Kill(); w.cmd.Wait() }
func (w *child) infer(dst io.Writer, n uint32, b []byte) error {
	watch := time.AfterFunc(3*time.Minute, func() { w.cmd.Process.Kill() })
	defer watch.Stop()
	if _, e := w.in.Write(b); e != nil {
		return e
	}
	return relayReply(dst, w.out, n)
}
