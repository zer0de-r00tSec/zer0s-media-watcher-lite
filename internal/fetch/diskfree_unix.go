//go:build unix

package fetch

import "syscall"

// freeBytes liefert den freien Platz des Dateisystems (0, false wenn unbekannt).
func freeBytes(path string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	return st.Bavail * uint64(st.Bsize), true
}
