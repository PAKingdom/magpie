package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func hideChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}
func refresh(dir string) error {
	if _, err := os.Stat(filepath.Join(dir, "client", "client.crt")); err != nil {
		return err
	}
	return renew(dir)
}
