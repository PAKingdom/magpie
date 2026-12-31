package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/yetone/magpie/internal/proc"
	"golang.org/x/sys/windows"
)

func TestStopIdentityDenial(t *testing.T) {
	denied := fmt.Errorf("query process name: %w", windows.ERROR_ACCESS_DENIED)
	if !staleAccessDenied(0, denied) {
		t.Fatal("query-only lookup should allow a stale inaccessible PID")
	}
	if staleAccessDenied(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, denied) {
		t.Fatal("stop must propagate access denial and retain the PID record")
	}
}

func TestPrivateInstall(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "PF $test")
	if err := createBridgeDir(dir, true); err != nil {
		t.Fatal(err)
	}
	if err := createBridgeDir(dir, true); err == nil {
		t.Fatal("reused existing directory")
	}
	if err := checkBridgeDir(dir, false); err == nil {
		t.Fatal("portable mistaken for registered")
	}
	if err := checkBridgeDir(dir, true); err != nil {
		t.Fatal(err)
	}
	if err := writeOverride(dir); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "compose.pfbridge.yaml"))
	s := string(b)
	if err != nil || strings.Count(s, "read_only: true") != 2 || strings.Contains(s, "server.key") || !strings.Contains(s, "$$test/client") || !strings.Contains(s, "/run/pfbridge") || !strings.Contains(s, "pf-v5-linux-amd64/pf-serve-vulkan") {
		t.Fatal(s, err)
	}
}
func TestPortableLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "PFBridge")
	a := bridgeManager{control: func(string, string) error { return nil }, provision: func(dir string) error {
		return os.WriteFile(filepath.Join(dir, "model.gguf"), []byte("synthetic"), 0600)
	}}
	call := func(cmd string, flags ...string) error {
		return a.run(append([]string{cmd, "--portable", dir, "--silent"}, flags...))
	}
	for _, cmd := range []string{"install", "status", "stop", "repair"} {
		if err := call(cmd); err != nil {
			t.Fatal(cmd, err)
		}
	}
	extra := filepath.Join(dir, "unrelated")
	if err := os.WriteFile(extra, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if call("uninstall") == nil {
		t.Fatal("removed foreign files")
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if err := call("uninstall", "--keep-model"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "model.gguf" {
		t.Fatal(entries, err)
	}
	if call("uninstall") == nil {
		t.Fatal("accepted unmarked directory")
	}
}
func TestInterruptedInstall(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pf")
	if err := createBridgeDir(dir, true); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"client", "win"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	a := bridgeManager{control: func(string, string) error { return nil }, provision: func(string) error { return nil }}
	for _, cmd := range []string{"repair", "uninstall"} {
		files := []string{".pf-0", ".pf-v5.zip", "client/.pf-1234567890", "win/.pf-42"}
		for _, name := range files {
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.run([]string{cmd, "--portable", dir, "--silent"}); err != nil {
			t.Fatal(cmd, err)
		}
		for _, name := range files {
			if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
				t.Fatalf("%s left %s", cmd, name)
			}
		}
	}
}

func TestRejectUnsafeInstallTemps(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"client", "win"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".pf-", ".pf-1.txt", ".pf-v5.zip.old", "client/.pf-v5.zip", "win/.pf-v5.zip", "client/.pf-+2", "win/.pf-１"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := bridgeFiles(dir); err == nil {
			t.Fatal("accepted", name)
		}
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(dir, ".pf-123")
	if err := os.Mkdir(p, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := bridgeFiles(dir); err == nil {
		t.Fatal("accepted directory")
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(src, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(src, p); err != nil {
		t.Fatal(err)
	}
	if _, err := bridgeFiles(dir); err == nil {
		t.Fatal("accepted hard link")
	}
}

func TestStaleHostPID(t *testing.T) {
	for _, pid := range []int{4, os.Getpid()} {
		t.Run(fmt.Sprint(pid), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "pf")
			if err := createBridgeDir(dir, true); err != nil {
				t.Fatal(err)
			}
			pidfile := filepath.Join(dir, "host.pid")
			// A positive timestamp outside Windows' 100 ns clock resolution can never match.
			if err := os.WriteFile(pidfile, []byte(fmt.Sprintf("%d 1", pid)), 0600); err != nil {
				t.Fatal(err)
			}
			if err := bridgeControl(dir, "status"); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(pidfile); !os.IsNotExist(err) {
				t.Fatalf("expected stale host.pid removal, got %v", err)
			}
		})
	}
}

func TestManagedHost(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pf")
	if err := createBridgeDir(dir, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "host.pid"), []byte("1 0"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := bridgeControl(dir, "stop"); err == nil {
		t.Fatal("accepted invalid process identity")
	}
	if err := os.Remove(filepath.Join(dir, "host.pid")); err != nil {
		t.Fatal(err)
	}
	if err := bridgeControl(dir, "status"); err != nil {
		t.Fatal(err)
	}
	if err := bridgeControl(dir, "start"); err == nil {
		t.Fatal("started missing executable")
	}
	if !strings.Contains(bridgeCommands(dir)["UninstallString"], `" uninstall`) {
		t.Fatal("unquoted uninstaller")
	}
}

// Exercise the installed image without opening a listener or downloading assets.
func init() {
	if len(os.Args) != 3 || os.Getenv("PFBRIDGE_TEST_ROOT") == "" || os.Args[2] != os.Getenv("PFBRIDGE_TEST_ROOT") {
		return
	}
	switch os.Args[1] {
	case "blocked-helper":
		time.Sleep(15 * time.Second)
		os.Exit(0)
	case "legacy-worker":
		var b [1]byte
		os.Stdin.Read(b[:])
		time.Sleep(250 * time.Millisecond)
		os.Exit(0)
	case "host":
		if path := os.Getenv("PFBRIDGE_TEST_LEGACY"); path != "" {
			child := proc.Command(filepath.Join(os.Args[2], "win", "pf-serve-vulkan.exe"), "legacy-worker", os.Args[2])
			in, err := child.StdinPipe()
			if err != nil {
				panic(err)
			}
			defer in.Close()
			if err := proc.StartReaped(child); err != nil {
				panic(err)
			}
			if err := os.WriteFile(path, []byte(fmt.Sprint(child.Process.Pid)), 0600); err != nil {
				panic(err)
			}
			os.Stderr.WriteString("ready\n")
			time.Sleep(15 * time.Second)
			os.Exit(0)
		}
		release, err := hostGuard()
		if err != nil {
			panic(err)
		}
		defer release()
		if path := os.Getenv("PFBRIDGE_TEST_CHILDREN"); path != "" {
			child := proc.Command(os.Args[0], "blocked-helper", os.Args[2])
			if err := proc.StartReaped(child); err != nil {
				panic(err)
			}
			f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
			if err != nil {
				panic(err)
			}
			fmt.Fprintln(f, child.Process.Pid)
			f.Close()
			time.Sleep(350 * time.Millisecond)
		}
		os.Stderr.WriteString("ready\n")
		time.Sleep(15 * time.Second)
		os.Exit(0)
	case "remove-test":
		if err := manage([]string{"uninstall", "--portable", os.Args[2]}); err != nil {
			panic(err)
		}
		os.Exit(0)
	}
}
func TestRepairRunningLegacyHost(t *testing.T) {
	root := t.TempDir()
	dir, path := filepath.Join(root, "pf"), filepath.Join(root, "worker.pid")
	t.Setenv("PFBRIDGE_TEST_ROOT", dir)
	t.Setenv("PFBRIDGE_TEST_LEGACY", path)
	a := bridgeManager{control: bridgeControl, provision: func(dir string) error {
		if err := os.MkdirAll(filepath.Join(dir, "win"), 0700); err != nil {
			return err
		}
		image, err := os.ReadFile(filepath.Join(dir, bridgeExe))
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "win", "pf-serve-vulkan.exe"), image, 0700)
	}}
	for _, cmd := range []string{"install", "start"} {
		if err := a.run([]string{cmd, "--portable", dir}); err != nil {
			t.Fatal(err)
		}
	}
	pidfile := filepath.Join(dir, "host.pid")
	data, err := os.ReadFile(pidfile)
	var pid uint32
	var stamp int64
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Sscan(string(data), &pid, &stamp); err != nil {
		t.Fatal(err)
	}
	host, err := openRecordedHost(pid, stamp, filepath.Join(dir, bridgeExe), windows.SYNCHRONIZE|windows.PROCESS_TERMINATE)
	if err != nil || host == 0 {
		t.Fatal("missing host", err)
	}
	defer windows.CloseHandle(host)
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var workerPID uint32
	if _, err := fmt.Sscan(string(data), &workerPID); err != nil {
		t.Fatal(err)
	}
	worker, err := windows.OpenProcess(windows.SYNCHRONIZE, false, workerPID)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(worker)
	defer func() {
		windows.TerminateProcess(host, 0)
		windows.WaitForSingleObject(worker, 2000)
	}()
	// A conflicting job must block fallback even with a valid host record.
	for _, name := range []string{"mismatch", "denied"} {
		t.Run(name, func(t *testing.T) {
			var sa windows.SecurityAttributes
			sa.Length = uint32(unsafe.Sizeof(sa))
			if name == "denied" {
				sd, err := windows.SecurityDescriptorFromString("D:P(D;;GA;;;WD)")
				if err != nil {
					t.Fatal(err)
				}
				sa.SecurityDescriptor = sd
			}
			job, err := windows.CreateJobObject(&sa, jobName(pid))
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(job)
			err = bridgeControl(dir, "stop")
			if name == "denied" && !errors.Is(err, windows.ERROR_ACCESS_DENIED) || name == "mismatch" && fmt.Sprint(err) != "host job mismatch" {
				t.Fatalf("unexpected stop result: %v", err)
			}
			if state, err := windows.WaitForSingleObject(host, 0); err != nil || state != uint32(windows.WAIT_TIMEOUT) {
				t.Fatal("host stopped", state, err)
			}
			if b, err := os.ReadFile(pidfile); err != nil || string(b) != fmt.Sprint(pid, " ", stamp) {
				t.Fatal("host record changed", err)
			}
		})
	}
	if err := a.run([]string{"repair", "--portable", dir}); err != nil {
		t.Fatal(err)
	}
	if state, err := windows.WaitForSingleObject(worker, 0); err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatal("worker still running after repair", state, err)
	}
	if _, err := os.Stat(pidfile); !os.IsNotExist(err) {
		t.Fatal("legacy PID record remains", err)
	}
}

func TestPortableSelfRemoval(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "test $' PF")
	t.Setenv("PFBRIDGE_TEST_ROOT", dir)
	a := bridgeManager{provision: func(string) error { return nil }, control: bridgeControl}
	for _, cmd := range []string{"install", "start", "status", "stop"} {
		if err := a.run([]string{cmd, "--portable", dir}); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := proc.Command(filepath.Join(dir, bridgeExe), "remove-test", dir).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	for range 100 {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("install directory remains")
}
func TestRegisteredReinstallWithModel(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	dir := filepath.Join(base, "MagpiePFBridge")
	count := 0
	a := bridgeManager{control: func(string, string) error { return nil }, register: func(string, bool) error { return nil }, provision: func(path string) error {
		if path != dir {
			t.Fatalf("unexpected directory %s", path)
		}
		count++
		p := filepath.Join(dir, "model.gguf")
		if count == 1 {
			return os.WriteFile(p, []byte("model"), 0600)
		}
		if b, _ := os.ReadFile(p); string(b) != "model" {
			t.Fatal("lost retained model")
		}
		return nil
	}}
	for _, args := range [][]string{{"install"}, {"uninstall", "--keep-model"}, {"install"}, {"uninstall"}} {
		if err := a.run(args); err != nil {
			t.Fatal(args, err)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("root remains")
	}
}
func TestConcurrentStartAndStopBlockedHelper(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "pf")
	path := filepath.Join(root, "children")
	t.Setenv("PFBRIDGE_TEST_ROOT", dir)
	t.Setenv("PFBRIDGE_TEST_CHILDREN", path)
	a := bridgeManager{provision: func(string) error { return nil }, control: bridgeControl}
	if err := a.run([]string{"install", "--portable", dir}); err != nil {
		t.Fatal(err)
	}
	defer bridgeControl(dir, "stop")
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- bridgeControl(dir, "start") }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(strings.Fields(string(b))) != 1 {
		t.Errorf("expected one helper, got %s", b)
	}
	var pid uint32
	if _, err := fmt.Sscan(string(b), &pid); err != nil {
		t.Fatal(err)
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	if err := bridgeControl(dir, "stop"); err != nil {
		t.Fatal(err)
	}
	if state, err := windows.WaitForSingleObject(h, 0); err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatalf("helper still running after stop: %d %v", state, err)
	}
}
func TestStopRejectsBadIdentity(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pf")
	if err := createBridgeDir(dir, true); err != nil {
		t.Fatal(err)
	}
	h, stamp, err := bridgeProcess(uint32(os.Getpid()), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	path := filepath.Join(dir, "host.pid")
	for _, record := range []string{"1 1 junk", fmt.Sprint(os.Getpid(), " ", stamp)} {
		if err := os.WriteFile(path, []byte(record), 0600); err != nil {
			t.Fatal(err)
		}
		if err := bridgeControl(dir, "stop"); err == nil {
			t.Errorf("accepted %q", record)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != record {
			t.Errorf("lost pid record %q: %v", record, err)
		}
	}
}
