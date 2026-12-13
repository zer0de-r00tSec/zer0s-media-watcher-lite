//go:build !linux

package pipeline

func fsInfo(string) (ram bool, free uint64, ok bool) { return false, 0, false }
