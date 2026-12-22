package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/yetone/magpie/internal/lazyre"
	"github.com/yetone/magpie/internal/proc"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const bridgeMarker = ".pfbridge"

var installTemp = lazyre.New(`^((client/|win/)?\.pf-[0-9]+|\.pf-v5\.zip)$`)

func bridgeACL() (*windows.SECURITY_DESCRIPTOR, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + u.User.Sid.String() + ")")
}

func bridgeIdentity(dir string, portable bool) string {
	return fmt.Sprintf("PFBridge/v1 portable=%t %s", portable, dir)
}

func createBridgeDir(dir string, portable bool) error {
	sd, err := bridgeACL()
	if err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if err = windows.CreateDirectory(p, &sa); err != nil {
		if portable || !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return err
		}
		if err = checkBridgeACL(dir); err != nil {
			return err
		}
		files, err := bridgeFiles(dir)
		if err != nil {
			return err
		}
		if len(files) != 1 || files[0] != "model.gguf" {
			return errors.New("installation directory exists, use repair for an existing installation")
		}
	}
	if err = os.WriteFile(filepath.Join(dir, bridgeMarker), []byte(bridgeIdentity(dir, portable)), 0600); err != nil {
		return err
	}
	return checkBridgeDir(dir, portable)
}

func checkBridgeACL(dir string) error {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || !strings.EqualFold(real, dir) {
		return fmt.Errorf("unsafe installation path %q", dir)
	}
	want, err := bridgeACL()
	if err != nil {
		return err
	}
	got, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	if got.String() != want.String() {
		return fmt.Errorf("unexpected installation ACL %s", got.String())
	}
	return nil
}

func checkBridgeDir(dir string, portable bool) error {
	if err := checkBridgeACL(dir); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(dir, bridgeMarker))
	if err != nil || !strings.EqualFold(string(data), bridgeIdentity(dir, portable)) {
		return fmt.Errorf("unrecognized PFBridge installation %q", dir)
	}
	return nil
}

func writeOverride(dir string) error {
	client := strings.ReplaceAll(filepath.ToSlash(filepath.Join(dir, "client")), "$", "$$")
	text := fmt.Sprintf(`services:
  magpie:
    volumes:
      - type: bind
        source: %q
        target: /run/pfbridge
        read_only: true
        bind:
          create_host_path: false
      - type: bind
        source: %q
        target: /config/cache/magpie/privacy-filter/pf-v5-linux-amd64/pf-serve-vulkan
        read_only: true
        bind:
          create_host_path: false
`, client, client+"/pf-serve-vulkan")
	return os.WriteFile(filepath.Join(dir, "compose.pfbridge.yaml"), []byte(text), 0600)
}

const bridgeExe = "PFBridge.exe"
const usage = "PFBridge install|status|start|stop|repair|test|benchmark|uninstall [--portable DIR] [--silent] [--keep-model (uninstall only)]"

type bridgeManager struct {
	provision func(string) error
	measure   func(string, bool) error
	register  func(string, bool) error
	control   func(string, string) error
}

func (a bridgeManager) run(args []string) error {
	flags := flag.NewFlagSet("PFBridge", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	portable := flags.String("portable", "", "new private directory")
	keep := flags.Bool("keep-model", false, "retain model.gguf")
	silent := flags.Bool("silent", false, "no prompts")
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd := args[0]
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 || (*keep && cmd != "uninstall") {
		return errors.New(usage)
	}
	local := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "portable" {
			local = true
		}
	})
	dir := *portable
	if !local {
		base, err := os.UserCacheDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(base, "MagpiePFBridge")
	}
	dir = filepath.Clean(dir)
	if !filepath.IsAbs(dir) || len(filepath.VolumeName(dir)) != 2 || filepath.Dir(dir) == dir || strings.Contains(dir[2:], ":") {
		return fmt.Errorf("expected absolute local installation path")
	}
	if cmd == "install" {
		parent := filepath.Dir(dir)
		real, err := filepath.EvalSymlinks(parent)
		if err != nil || !strings.EqualFold(parent, real) {
			return fmt.Errorf("unsafe installation parent %q", parent)
		}
		if err := createBridgeDir(dir, local); err != nil {
			return err
		}
	} else if err := checkBridgeDir(dir, local); err != nil {
		return err
	}
	files, err := bridgeFiles(dir)
	if err != nil {
		return err
	}
	switch cmd {
	case "install", "repair":
		if cmd == "repair" {
			if err := a.control(dir, "stop"); err != nil {
				return err
			}
			for _, name := range files {
				if installTemp.MatchString(name) {
					if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
						return err
					}
				}
			}
		}
		self, err := os.Executable()
		if err != nil {
			return err
		}
		dst := filepath.Join(dir, bridgeExe)
		if !strings.EqualFold(self, dst) {
			b, err := os.ReadFile(self)
			if err != nil {
				return err
			}
			if err = os.WriteFile(dst, b, 0700); err != nil {
				return err
			}
		}
		if err = a.provision(dir); err != nil {
			return err
		}
		if err = writeOverride(dir); err != nil {
			return err
		}
		if !local {
			if err = a.register(dir, true); err != nil {
				return err
			}
			if err = a.control(dir, "start"); err != nil {
				return err
			}
		}
		if !*silent {
			fmt.Println("PFBridge installed in", dir)
		}
		return nil
	case "start", "stop", "status":
		return a.control(dir, cmd)
	case "test", "benchmark":
		return a.measure(dir, cmd == "benchmark")
	case "uninstall":
		if err = a.control(dir, "stop"); err != nil {
			return err
		}
		if !local {
			if err = a.register(dir, false); err != nil {
				return err
			}
		}
		for i := len(files) - 1; i >= 0; i-- {
			name := files[i]
			if name == bridgeMarker || name == bridgeExe || (*keep && name == "model.gguf") {
				continue
			}
			if err = os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return finishRemoval(dir, *keep)
	}
	return errors.New(usage)
}

// Preflight the complete tree. Never recursively delete an installation path.
func bridgeFiles(dir string) ([]string, error) {
	var names []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return fmt.Errorf("unsafe reparse point %q", path)
		}
		if path == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		switch name {
		case "client", "win":
			if !d.IsDir() {
				return fmt.Errorf("expected directory %q", path)
			}
		default:
			if !installTemp.MatchString(name) {
				return fmt.Errorf("unexpected file %q", path)
			}
			fallthrough
		case bridgeMarker, bridgeExe, "model.gguf", "server.crt", "server.key", "client.crt", "client/client.crt", "client/server.crt", "client/client.key", "client/pf-serve-vulkan", "win/pf-serve-vulkan.exe", "compose.pfbridge.yaml", "host.pid", "host.log":
			if !info.Mode().IsRegular() {
				return fmt.Errorf("unsafe file %q", path)
			}
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			var data windows.ByHandleFileInformation
			err = windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &data)
			f.Close()
			if err != nil || data.NumberOfLinks != 1 {
				return fmt.Errorf("unsafe file links %q", path)
			}
		}
		names = append(names, name)
		return nil
	})
	return names, err
}

func finishRemoval(dir string, keep bool) error {
	exe := filepath.Join(dir, bridgeExe)
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if strings.EqualFold(self, exe) {
		// A running Windows image cannot unlink itself. Pass paths as data only.
		sys, err := windows.GetSystemDirectory()
		if err != nil {
			return err
		}
		script := `$ErrorActionPreference='Stop'; Wait-Process -Id $env:PF_PARENT -ErrorAction SilentlyContinue; [IO.File]::Delete($env:PF_IMAGE); [IO.File]::Delete($env:PF_MARKER)`
		if !keep {
			script += `; [IO.Directory]::Delete($env:PF_ROOT)`
		}
		cleanup := proc.Command(filepath.Join(sys, `WindowsPowerShell\v1.0\powershell.exe`), "-NoProfile", "-NonInteractive", "-Command", script)
		cleanup.Dir = sys
		cleanup.Env = append(os.Environ(), fmt.Sprintf("PF_PARENT=%d", os.Getpid()), "PF_IMAGE="+exe, "PF_MARKER="+filepath.Join(dir, bridgeMarker), "PF_ROOT="+dir)
		hideChild(cleanup)
		return proc.StartReaped(cleanup)
	}
	if err := os.Remove(exe); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(filepath.Join(dir, bridgeMarker)); err != nil {
		return err
	}
	if keep {
		return nil
	}
	return os.Remove(dir)
}

func manage(args []string) error {
	a := bridgeManager{provision: provision, measure: measure, register: registerBridge, control: bridgeControl}
	if len(args) == 2 && args[0] == "start" && args[1] == "--silent" {
		// Never hide a shared terminal. The login launcher may own a new console.
		kernel := windows.NewLazySystemDLL("kernel32.dll")
		var ids [2]uint32
		if n, _, _ := kernel.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&ids[0])), 2); n == 1 && ids[0] == uint32(os.Getpid()) {
			if hwnd, _, _ := kernel.NewProc("GetConsoleWindow").Call(); hwnd != 0 {
				windows.NewLazySystemDLL("user32.dll").NewProc("ShowWindow").Call(hwnd, windows.SW_HIDE)
			}
		}
	}
	if len(args) != 0 {
		return a.run(args)
	}
	title, _ := windows.UTF16PtrFromString("Magpie PFBridge " + version)
	msg, _ := windows.UTF16PtrFromString("为当前用户安装 PFBridge、下载模型并在登录时自动启动？\n将单独生成 Compose 配置，不会修改正在运行的服务。")
	answer, err := windows.MessageBox(0, msg, title, windows.MB_YESNO|windows.MB_ICONQUESTION|windows.MB_DEFBUTTON2)
	if err != nil || answer != 6 /* IDYES */ {
		return err
	}
	err = a.run([]string{"install"})
	result := "安装完成。请手动检查并应用 compose.pfbridge.yaml。"
	if err != nil {
		result = err.Error()
	}
	msg, _ = windows.UTF16PtrFromString(result)
	windows.MessageBox(0, msg, title, windows.MB_OK)
	return err
}

func bridgeCommands(dir string) map[string]string {
	exe := filepath.Join(dir, bridgeExe)
	uninstall := `"` + exe + `" uninstall`
	return map[string]string{"DisplayName": "Magpie PFBridge", "DisplayVersion": version, "DisplayIcon": exe, "InstallLocation": dir, "UninstallString": uninstall, "QuietUninstallString": uninstall + " --silent"}
}

func registerBridge(dir string, install bool) error {
	const run = `Software\Microsoft\Windows\CurrentVersion\Run`
	const app = `Software\Microsoft\Windows\CurrentVersion\Uninstall\MagpiePFBridge`
	const name = "MagpiePFBridge"
	if !install {
		k, err := registry.OpenKey(registry.CURRENT_USER, run, registry.SET_VALUE)
		if err == nil {
			defer k.Close()
			err = k.DeleteValue(name)
		}
		if err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		err = registry.DeleteKey(registry.CURRENT_USER, app)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, app, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	for field, value := range bridgeCommands(dir) {
		if err = k.SetStringValue(field, value); err != nil {
			return err
		}
	}
	startup, _, err := registry.CreateKey(registry.CURRENT_USER, run, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer startup.Close()
	return startup.SetStringValue(name, `"`+filepath.Join(dir, bridgeExe)+`" start --silent`)
}

func bridgeProcess(pid, extraAccess uint32) (windows.Handle, int64, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|extraAccess, false, pid)
	if err != nil {
		return 0, 0, err
	}
	var created, exit, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(h, &created, &exit, &kernel, &user); err != nil {
		windows.CloseHandle(h)
		return 0, 0, err
	}
	if exit != (windows.Filetime{}) {
		windows.CloseHandle(h)
		return 0, 0, windows.ERROR_INVALID_PARAMETER
	}
	return h, created.Nanoseconds(), nil
}

func staleAccessDenied(extraAccess uint32, err error) bool {
	return extraAccess == 0 && errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

// A zero handle indicates a stale record. Only request stop rights after a query-only match.
func openRecordedHost(pid uint32, stamp int64, exe string, extraAccess uint32) (windows.Handle, error) {
	h, created, err := bridgeProcess(pid, extraAccess)
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) || (extraAccess == 0 && errors.Is(err, windows.ERROR_ACCESS_DENIED)) {
			return 0, nil
		}
		return 0, err
	}
	if created != stamp {
		windows.CloseHandle(h)
		return 0, nil
	}
	match, err := processImageMatches(h, exe)
	if err != nil {
		windows.CloseHandle(h)
		if staleAccessDenied(extraAccess, err) {
			return 0, nil
		}
		return 0, err
	}
	if !match {
		windows.CloseHandle(h)
		return 0, errors.New("host executable mismatch")
	}
	return h, nil
}

func processImageMatches(h windows.Handle, exe string) (bool, error) {
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return false, err
	}
	return strings.EqualFold(windows.UTF16ToString(buf[:n]), exe), nil
}

func bridgeControl(dir, cmd string) error {
	unlock, err := lockControl(dir)
	if err != nil {
		return err
	}
	defer unlock()
	pidfile := filepath.Join(dir, "host.pid")
	exe := filepath.Join(dir, bridgeExe)
	data, err := os.ReadFile(pidfile)
	if err == nil {
		var pid uint32
		var stamp int64
		if _, err = fmt.Sscan(string(data), &pid, &stamp); err != nil || pid == 0 || stamp <= 0 || strings.TrimSpace(string(data)) != fmt.Sprint(pid, " ", stamp) {
			return errors.New("invalid host.pid")
		}
		// A denied stop must leave the record intact for a retry.
		var access uint32
		if cmd == "stop" {
			access = windows.SYNCHRONIZE
		}
		h, err := openRecordedHost(pid, stamp, exe, access)
		if err != nil {
			return err
		}
		if h != 0 {
			defer windows.CloseHandle(h)
			if cmd != "stop" {
				if cmd == "status" {
					fmt.Println("running", pid)
				}
				return nil
			}
			// Recheck both identity fields before checking job membership.
			stop, err := openRecordedHost(pid, stamp, exe, windows.SYNCHRONIZE|windows.PROCESS_QUERY_INFORMATION)
			if err != nil {
				return err
			}
			if stop != 0 {
				defer windows.CloseHandle(stop)
				if err = stopHost(stop, pid, stamp, exe); err != nil {
					return err
				}
			}
		}
		if err = os.Remove(pidfile); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if cmd == "status" {
		fmt.Println("stopped")
	}
	if cmd != "start" {
		return nil
	}
	logPath := filepath.Join(dir, "host.log")
	log, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer log.Close()
	child := proc.Command(exe, "host", dir)
	hideChild(child)
	child.Dir = dir
	child.Stderr = log
	if err = proc.StartReaped(child); err != nil {
		return err
	}
	h, created, err := bridgeProcess(uint32(child.Process.Pid), windows.SYNCHRONIZE)
	if err != nil {
		child.Process.Kill()
		return err
	}
	defer windows.CloseHandle(h)
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); {
		state, err := windows.WaitForSingleObject(h, 100)
		if err != nil || state != uint32(windows.WAIT_TIMEOUT) {
			return fmt.Errorf("host exited, see %s", logPath)
		}
		var ready [5]byte
		if _, err = log.ReadAt(ready[:], 0); err == nil && string(ready[:]) == "ready" {
			err = os.WriteFile(pidfile, []byte(fmt.Sprint(child.Process.Pid, " ", created)), 0600)
			if err != nil {
				child.Process.Kill()
			}
			return err
		}
	}
	child.Process.Kill()
	return errors.New("host startup timed out")
}
