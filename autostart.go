//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// The autostart entry launches the tray app, which starts the collector.
// The web UI edits it through the same registry key the tray menu uses.
const runKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
const runValue = "BasaltCost"

func trayExePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(exe), "basalt-tray.exe"), nil
}

func runReg(args ...string) error {
	c := exec.Command("reg.exe", args...)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	out, err := c.CombinedOutput()
	if err != nil {
		return fmt.Errorf("reg %v: %v: %s", args, err, out)
	}
	return nil
}

func autostartEnabled() (bool, error) {
	c := exec.Command("reg.exe", "query", runKey, "/v", runValue)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
	_, err := c.CombinedOutput()
	if err != nil {
		// reg query exits non-zero when the value is absent.
		return false, nil
	}
	return true, nil
}

func setAutostart(enabled bool) error {
	if !enabled {
		// Deleting a missing value exits non-zero; treat as success.
		_ = runReg("delete", runKey, "/v", runValue, "/f")
		return nil
	}
	exe, err := trayExePath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(exe); err != nil {
		return fmt.Errorf("basalt-tray.exe not found: %s", exe)
	}
	return runReg("add", runKey, "/v", runValue, "/t", "REG_SZ", "/d", "\""+exe+"\"", "/f")
}
