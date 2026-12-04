//go:build !unix

package main

import "os"

func checkEnvFilePerms(*os.File, string) error { return nil }

func restrictUmask() {}
