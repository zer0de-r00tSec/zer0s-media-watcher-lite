//go:build unix

package main

import "syscall"

func setUmask(u int) { syscall.Umask(u) }
