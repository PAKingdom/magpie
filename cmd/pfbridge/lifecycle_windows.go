package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Lock beyond EOF so concurrent installation identity checks can read the marker.
// Windows releases the byte range even if the controlling process exits abruptly.
func lockControl(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, bridgeMarker), os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	h := windows.Handle(f.Fd())
	pos := windows.Overlapped{OffsetHigh: 1}
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &pos); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		windows.UnlockFileEx(h, 0, 1, 0, &pos)
		f.Close()
	}, nil
}

var jobKernel = windows.NewLazySystemDLL("kernel32.dll")

func jobName(pid uint32) *uint16 {
	name, _ := windows.UTF16PtrFromString(fmt.Sprintf(`Global\MagpiePFBridge-%d`, pid))
	return name
}

// Assign before any helper can launch. Descendants inherit membership at
// creation, including a worker still blocked on its startup banner.
func hostGuard() (func(), error) {
	// The x/sys wrapper discards ERROR_ALREADY_EXISTS on a successful open.
	raw, _, err := jobKernel.NewProc("CreateJobObjectW").Call(0, uintptr(unsafe.Pointer(jobName(windows.GetCurrentProcessId()))))
	if raw == 0 {
		return nil, err
	}
	job := windows.Handle(raw)
	closeJob := func() { windows.CloseHandle(job) }
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		closeJob()
		return nil, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		closeJob()
		return nil, err
	}
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		closeJob()
		return nil, err
	}
	return closeJob, nil
}

// Pre-job hosts own the worker's stdin. Stop only the reverified host and
// let the worker exit on EOF. Keep the host handle open to pin its PID.
func stopLegacyHost(pid uint32, stamp int64, exe string) error {
	host, err := openRecordedHost(pid, stamp, exe, windows.SYNCHRONIZE|windows.PROCESS_TERMINATE)
	if err != nil || host == 0 {
		return err
	}
	defer windows.CloseHandle(host)
	if err := windows.TerminateProcess(host, 0); err != nil {
		return err
	}
	deadline := time.Now().Add(10 * time.Second)
	wait := func(h windows.Handle) error {
		state, err := windows.WaitForSingleObject(h, uint32(max(0, time.Until(deadline).Milliseconds())))
		if err != nil {
			return err
		}
		if state != windows.WAIT_OBJECT_0 {
			return errors.New("host or GPU helper did not stop")
		}
		return nil
	}
	if err := wait(host); err != nil {
		return err
	}
	// Snapshot after exit so even a worker launched during stop is visible.
	var created, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(host, &created, &exit, &kernel, &user); err != nil {
		return err
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap)
	worker := filepath.Join(filepath.Dir(exe), "win", "pf-serve-vulkan.exe")
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ParentProcessID != pid {
			continue
		}
		h, started, lookupErr := bridgeProcess(e.ProcessID, windows.SYNCHRONIZE)
		if lookupErr != nil {
			continue // Already gone or unverifiable. Never terminate by PID.
		}
		if started >= stamp && started <= exit.Nanoseconds() {
			if matches, _ := processImageMatches(h, worker); matches {
				lookupErr = wait(h)
			}
		}
		windows.CloseHandle(h)
		if lookupErr != nil {
			return lookupErr
		}
	}
	if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil
	}
	return err
}

func stopHost(host windows.Handle, pid uint32, stamp int64, exe string) error {
	const jobQueryAndTerminate = 0x0004 | 0x0008
	raw, _, err := jobKernel.NewProc("OpenJobObjectW").Call(jobQueryAndTerminate, 0, uintptr(unsafe.Pointer(jobName(pid))))
	if raw == 0 {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return stopLegacyHost(pid, stamp, exe)
		}
		return fmt.Errorf("open host job: %w", err)
	}
	job := windows.Handle(raw)
	defer windows.CloseHandle(job)
	var member int32
	ok, _, err := jobKernel.NewProc("IsProcessInJob").Call(uintptr(host), raw, uintptr(unsafe.Pointer(&member)))
	if ok == 0 {
		return err
	}
	if member == 0 {
		return errors.New("host job mismatch")
	}
	if err := windows.TerminateJobObject(job, 0); err != nil {
		return err
	}
	// Termination is asynchronous. The host handle alone says nothing about
	// helpers still exiting, and a job handle is not a general empty-job event.
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION
		var info struct {
			User, Kernel, PeriodUser, PeriodKernel int64
			Faults, Total, Active, Terminated      uint32
		}
		if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); err != nil {
			return err
		}
		if info.Active == 0 {
			state, err := windows.WaitForSingleObject(host, 1000)
			if err != nil {
				return err
			}
			if state == windows.WAIT_OBJECT_0 {
				return nil
			}
			break
		}
	}
	return errors.New("host or GPU helper did not stop")
}
