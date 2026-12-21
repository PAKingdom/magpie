package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// pf-v5: one UTF-8 string, then status, hit count and variable-length records.
func measureRequest(w io.Writer, r io.Reader, text string) (uint32, error) {
	frame := binary.LittleEndian.AppendUint32(nil, 1)
	frame = binary.LittleEndian.AppendUint32(frame, uint32(len(text)))
	if _, err := w.Write(append(frame, text...)); err != nil {
		return 0, err
	}
	var reply bytes.Buffer
	if err := relayReply(&reply, r, 1); err != nil {
		return 0, err
	}
	if binary.LittleEndian.Uint32(reply.Bytes()) != 0 {
		return 0, errors.New("pf-v5 inference failed")
	}
	return binary.LittleEndian.Uint32(reply.Bytes()[4:]), nil
}

func measure(dir string, benchmark bool) error {
	root, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	exe := filepath.Join(root, "win", "pf-serve-vulkan.exe")
	model := filepath.Join(root, "model.gguf")
	if !checked(exe, exeHash) || !checked(model, modelHash) {
		return errors.New("pf-v5 file mismatch")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, model)
	cmd.Dir = filepath.Dir(exe)
	hideChild(cmd)
	return runMeasurement(ctx, cmd, benchmark, os.Stdout, systemVRAM)
}

func runMeasurement(ctx context.Context, cmd *exec.Cmd, benchmark bool, w io.Writer, vram func(context.Context) string) (err error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer out.Close()
	fmt.Fprintln(w, "system_vram_used before", vram(ctx))
	start := time.Now()
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		fmt.Fprintln(w, "system_vram_used after", vram(ctx))
	}()
	r := bufio.NewReader(out)
	line, err := r.ReadSlice('\n')
	cold := time.Since(start)
	var hello struct {
		Device string
		GPU    bool
	}
	if err != nil || json.Unmarshal(line, &hello) != nil || !hello.GPU || strings.TrimSpace(hello.Device) == "" || strings.ContainsAny(hello.Device, "\r\n\x1b") {
		return errors.New("invalid or non-GPU pf-v5 startup")
	}
	fmt.Fprintf(w, "pf-v5 synthetic device=%s cold_load_ms=%.2f\n", hello.Device, msMeasure(cold))
	fmt.Fprintln(w, "system_vram_used loaded", vram(ctx))
	if err = reportRSS(w, cmd.Process.Pid, "loaded"); err != nil {
		return err
	}
	for _, input := range []struct {
		name    string
		repeats int
	}{{"short", 1}, {"long", 16}} {
		if err = measureSeries(w, in, r, input.name, input.repeats, benchmark); err != nil {
			return err
		}
	}
	if err = reportRSS(w, cmd.Process.Pid, "post_inference"); err != nil {
		return err
	}
	in.Close()
	stop := time.AfterFunc(5*time.Second, func() { cmd.Process.Kill() })
	defer stop.Stop()
	if err = cmd.Wait(); err != nil {
		return fmt.Errorf("pf-v5 shutdown: %w", err)
	}
	state := cmd.ProcessState
	fmt.Fprintf(w, "child cpu_ms=%.2f (user + kernel, entire process)\n", msMeasure(state.UserTime()+state.SystemTime()))
	return nil
}

func msMeasure(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func measureSeries(w io.Writer, in io.Writer, out io.Reader, name string, repeats int, benchmark bool) error {
	const warm = 20
	var samples []time.Duration
	var warmHits uint64
	for i := 0; i <= warm; i++ {
		text := strings.Repeat(fmt.Sprintf("请联系测试用户 test%02d@example.org，寄往示例市测试路123号。Please confirm delivery. ", i), repeats)
		start := time.Now()
		hits, err := measureRequest(in, out, text)
		elapsed := time.Since(start)
		if err != nil {
			return fmt.Errorf("%s request %d: %w", name, i, err)
		}
		if i == 0 {
			fmt.Fprintf(w, "%s bytes=%d hits=%d first_ms=%.2f\n", name, len(text), hits, msMeasure(elapsed))
			if !benchmark {
				return nil
			}
			continue
		}
		warmHits += uint64(hits)
		samples = append(samples, elapsed)
	}
	slices.Sort(samples)
	// Nearest-rank p95. The first request for each size is excluded.
	fmt.Fprintf(w, "%s warm_n=%d warm_hits_total=%d warm_min_ms=%.2f warm_p50_ms=%.2f warm_p95_ms=%.2f warm_max_ms=%.2f\n", name, warm, warmHits,
		msMeasure(samples[0]), msMeasure((samples[(warm-1)/2]+samples[warm/2])/2),
		msMeasure(samples[(95*warm+99)/100-1]), msMeasure(samples[warm-1]))
	return nil
}

func reportRSS(w io.Writer, pid int, stage string) error {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	// PROCESS_MEMORY_COUNTERS uses SIZE_T for working set and quota counters.
	var m struct {
		Size, Faults  uint32
		Peak, Current uintptr
		Other         [6]uintptr
	}
	m.Size = uint32(unsafe.Sizeof(m))
	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")
	ok, _, err := proc.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.Size))
	if ok == 0 {
		return err
	}
	fmt.Fprintf(w, "child %s rss_mib=%.2f peak_rss_mib=%.2f\n", stage, float64(m.Current)/(1<<20), float64(m.Peak)/(1<<20))
	return nil
}

func systemVRAM(parent context.Context) string {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return "unavailable"
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "nvidia-smi.exe"), "--query-gpu=index,memory.used", "--format=csv,noheader,nounits")
	hideChild(cmd)
	b, err := cmd.Output()
	if err != nil {
		return "unavailable"
	}
	return formatVRAM(string(b))
}

func formatVRAM(csv string) string {
	var parts []string
	for line := range strings.SplitSeq(strings.TrimSpace(csv), "\n") {
		a, b, _ := strings.Cut(line, ",")
		index, e1 := strconv.ParseUint(strings.TrimSpace(a), 10, 32)
		used, e2 := strconv.ParseUint(strings.TrimSpace(b), 10, 64)
		if e1 != nil || e2 != nil {
			return "unavailable"
		}
		parts = append(parts, fmt.Sprintf("GPU%d=%dMiB", index, used))
	}
	return strings.Join(parts, " ")
}
