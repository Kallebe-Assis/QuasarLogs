//go:build linux

package system

import "syscall"

// Disk devolve total e livre (bytes) do sistema de arquivos onde está path.
func Disk(path string) (total, free uint64, err error) {
	var st syscall.Statfs_t
	if err = syscall.Statfs(path, &st); err != nil {
		return
	}
	total = st.Blocks * uint64(st.Bsize)
	free = st.Bavail * uint64(st.Bsize)
	return
}
