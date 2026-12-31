package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestMeasureProtocol(t *testing.T) {
	for _, tc := range []struct {
		response string
		ok       bool
	}{
		{"\x00\x00\x00\x00\x02\x00\x00\x00" + "012345678901\x03abc012345678901\x01z", true},
		{"\x01\x00\x00\x00", false},
		{"\x00\x00\x00\x00\xff\xff\xff\xff", false},
		{"\x00\x00\x00\x00\x01\x00\x00\x00012345678901\x03ab", false},
	} {
		var req bytes.Buffer
		reply := bytes.NewBufferString(tc.response)
		hits, err := measureRequest(&req, reply, "短文")
		if tc.ok != (err == nil) || tc.ok && (hits != 2 || reply.Len() != 0) {
			t.Fatalf("hits=%d err=%v", hits, err)
		}
		b := req.Bytes()
		if len(b) != 14 || binary.LittleEndian.Uint32(b) != 1 || binary.LittleEndian.Uint32(b[4:]) != 6 || string(b[8:]) != "短文" {
			t.Fatal("invalid request frame")
		}
	}
}
func TestMeasureChild(t *testing.T) {
	mode := os.Getenv("PFBRIDGE_TEST_MEASURE")
	if mode == "" {
		return
	}
	if mode == "stall" {
		time.Sleep(15 * time.Second)
		os.Exit(2)
	}
	fmt.Fprintln(os.Stderr, "private")
	fmt.Fprintln(os.Stdout, `{"gpu":true,"device":"Vulkan0","extra":"private"}`)
	for {
		var h [2]uint32
		err := binary.Read(os.Stdin, binary.LittleEndian, &h)
		if err == io.EOF {
			os.Exit(0)
		}
		if err != nil || h[0] != 1 || h[1] == 0 || h[1] > 16384 {
			os.Exit(3)
		}
		if _, err = io.CopyN(io.Discard, os.Stdin, int64(h[1])); err != nil {
			os.Exit(4)
		}
		io.WriteString(os.Stdout, "\x00\x00\x00\x00\x01\x00\x00\x00012345678901\x07private")
	}
}

func TestMeasureRun(t *testing.T) {
	for _, mode := range []string{"quick", "benchmark", "stall"} {
		t.Run(mode, func(t *testing.T) {
			timeout := 10 * time.Second
			if mode == "stall" {
				timeout = 500 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestMeasureChild$")
			cmd.Env = append(os.Environ(), "PFBRIDGE_TEST_MEASURE="+mode)
			var out bytes.Buffer
			samples := 0
			err := runMeasurement(ctx, cmd, mode == "benchmark", &out, func(context.Context) string {
				samples++
				if samples == 3 && cmd.ProcessState == nil {
					t.Error("sampled before wait")
				}
				return "GPU0=500MiB"
			})
			if cmd.ProcessState == nil {
				t.Fatal("not reaped")
			}
			if mode == "stall" {
				if err != context.DeadlineExceeded {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			s := out.String()
			if mode == "benchmark" && strings.Count(s, "warm_hits_total=20") != 2 {
				t.Fatal(s)
			}
			if samples != 3 || strings.Contains(s, "private") || strings.Contains(s, "example.org") || strings.Contains(s, "warm_p95_ms=") != (mode == "benchmark") {
				t.Fatal(s)
			}
			for _, key := range []string{"device=Vulkan0", "cold_load_ms=", "rss_mib=", "cpu_ms=", "short", "long", "hits=1", "before", "loaded", "after"} {
				if !strings.Contains(s, key) {
					t.Fatalf("missing %s in %s", key, s)
				}
			}
		})
	}
}

func TestMeasureUntrusted(t *testing.T) {
	if measure(t.TempDir(), false) == nil {
		t.Fatal("accepted missing files")
	}
}

func TestMeasureVRAM(t *testing.T) {
	if got := formatVRAM("0, 500\r\n1, 900\r\n"); got != "GPU0=500MiB GPU1=900MiB" {
		t.Fatal(got)
	}
	if got := formatVRAM("0, private"); got != "unavailable" {
		t.Fatal(got)
	}
}
