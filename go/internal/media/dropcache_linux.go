//go:build linux

package media

import (
	"os"
	"syscall"
)

const fadvDontNeed = 4 // POSIX_FADV_DONTNEED

// DropCache tells the system it can forget what it kept in memory of this file (reading thousands of films to
// inspect them would otherwise fill the server's memory with file cache, which TrueNAS counts as the app's RAM).
func DropCache(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	// fadvise64(fd, offset, len, advice)
	_, _, _ = syscall.Syscall6(syscall.SYS_FADVISE64, f.Fd(), 0, 0, fadvDontNeed, 0, 0)
}
