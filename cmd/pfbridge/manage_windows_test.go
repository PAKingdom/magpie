package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
			dir := t.TempDir()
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
	case "host":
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
func TestPortableSelfRemoval(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "test $' PF")
	t.Setenv("PFBRIDGE_TEST_ROOT", dir)
	a := bridgeManager{provision: func(string) error { return nil }, control: bridgeControl}
	for _, cmd := range []string{"install", "start", "status", "stop"} {
		if err := a.run([]string{cmd, "--portable", dir}); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command(filepath.Join(dir, bridgeExe), "remove-test", dir).CombinedOutput(); err != nil {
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
