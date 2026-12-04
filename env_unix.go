//go:build unix

package main

import (
	"fmt"
	"os"
	"syscall"
)

// checkEnvFilePerms rejects env files readable/writable by group or others
// or owned by another UID, preventing local credential leaks (HYT-06).
func checkEnvFilePerms(f *os.File, path string) error {
	fi, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat env file %s: %w", path, err)
	}
	if !fi.Mode().IsRegular() {
		return nil
	}
	perm := fi.Mode().Perm()
	if perm&0o077 != 0 {
		return fmt.Errorf("env file %s has overly broad permissions (%04o); run \"chmod 600 %s\" (or pass --allow-insecure-env to override)", path, perm, path)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("env file %s is owned by uid %d, expected %d (or pass --allow-insecure-env to override)", path, st.Uid, os.Geteuid())
	}
	return nil
}

// restrictUmask sets a private process umask so SQLite WAL/SHM sidecars and
// other runtime files are never created world-readable (HYT-11).
func restrictUmask() {
	syscall.Umask(0o077)
}
