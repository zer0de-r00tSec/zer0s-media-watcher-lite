//go:build linux

package pipeline

import "syscall"

// Dateisystem-Typen, die nie ein echtes Ziel sind: Unraid legt /mnt/remotes als
// tmpfs (1 MB) an. Ist ein Share nicht eingehängt, landet die Kopie sonst dort.
const (
	fsTmpfs = 0x01021994
	fsRamfs = 0x858458f6
)

func fsInfo(path string) (ram bool, free uint64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return false, 0, false
	}
	t := uint32(st.Type)
	return t == fsTmpfs || t == fsRamfs, st.Bavail * uint64(st.Bsize), true
}
