//go:build !windows

package main

import "errors"

func autostartEnabled() (bool, error) { return false, nil }

func setAutostart(bool) error {
	return errors.New("autostart is only supported on Windows")
}
