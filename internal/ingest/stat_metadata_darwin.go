//go:build darwin

package ingest

import (
	"os"
	"syscall"
)

func extractStatMetadata(info os.FileInfo) (statMetadata, bool) {
	if info == nil {
		return statMetadata{}, false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil {
		return statMetadata{}, false
	}
	return statMetadata{
		MtimeNs: stat.Mtimespec.Nano(),
		CtimeNs: stat.Ctimespec.Nano(),
		Inode:   int64(stat.Ino),
		Device:  int64(stat.Dev),
	}, true
}
