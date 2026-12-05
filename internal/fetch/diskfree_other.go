//go:build !unix

package fetch

func freeBytes(string) (uint64, bool) { return 0, false }
