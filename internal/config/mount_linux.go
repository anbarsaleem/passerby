package config

import (
	"os"
	"syscall"
)

func ownedByRoot(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == 0
}

func onReadOnlyMount(f *os.File) bool {
	const readOnly = 1 // ST_RDONLY
	var fs syscall.Statfs_t
	return syscall.Fstatfs(int(f.Fd()), &fs) == nil && fs.Flags&readOnly != 0
}
