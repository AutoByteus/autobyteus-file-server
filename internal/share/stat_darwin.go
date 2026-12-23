package share

import (
	"io/fs"
	"os"
	"syscall"
	"time"
)

// Times of a file, as its file system keeps them.
func Times(info fs.FileInfo) (access, modify, change time.Time) {
	st := info.Sys().(*syscall.Stat_t)
	return time.Unix(st.Atimespec.Unix()), time.Unix(st.Mtimespec.Unix()), time.Unix(st.Ctimespec.Unix())
}

// birthOf tells apart two files that have had the same number.
func birthOf(_ *os.Root, _ string, info fs.FileInfo) uint32 {
	st := info.Sys().(*syscall.Stat_t)
	return uint32(hash(time.Unix(st.Birthtimespec.Unix()).UTC().Format(time.RFC3339Nano)))
}
