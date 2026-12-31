//go:build !windows

package main

import (
	"errors"
	"os/exec"
)

func hideChild(*exec.Cmd)        {}
func refresh(string) error       { return errors.New("Windows host required") }
func manage([]string) error      { return errors.New("Windows required") }
func hostGuard() (func(), error) { return func() {}, nil }
