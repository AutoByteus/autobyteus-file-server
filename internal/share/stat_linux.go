package share

import (
	"encoding/binary"
	"io/fs"
	"os"
	"path"
	"syscall"
	"time"
	"unsafe"
)

// Times of a file, as its file system keeps them.
func Times(info fs.FileInfo) (access, modify, change time.Time) {
	st := info.Sys().(*syscall.Stat_t)
	return time.Unix(st.Atim.Unix()), time.Unix(st.Mtim.Unix()), time.Unix(st.Ctim.Unix())
}

// Of statx(2): the birth time is asked for, and a link is described rather than followed.
const (
	statxBirthTime   = 0x800
	atSymlinkNoLink  = 0x100
	statxSize        = 256
	statxBirthOffset = 80
)

// birthOf tells apart two files that have had the same number, which ext4 gives out again soon. It asks relative to the
// open parent folder, which cannot lead out of the share. A file system without birth times gives 0 for every file.
func birthOf(root *os.Root, at string, _ fs.FileInfo) uint32 {
	parent, err := root.Open(path.Dir(at))
	if err != nil {
		return 0
	}
	defer parent.Close()
	name, err := syscall.BytePtrFromString(path.Base(at))
	if err != nil {
		return 0
	}
	var result [statxSize]byte
	_, _, errno := syscall.Syscall6(sysStatx, parent.Fd(), uintptr(unsafe.Pointer(name)), atSymlinkNoLink, statxBirthTime,
		uintptr(unsafe.Pointer(&result[0])), 0)
	if errno != 0 || binary.NativeEndian.Uint32(result[:4])&statxBirthTime == 0 {
		return 0
	}
	seconds := int64(binary.NativeEndian.Uint64(result[statxBirthOffset:]))
	nanos := binary.NativeEndian.Uint32(result[statxBirthOffset+8:])
	return uint32(hash(time.Unix(seconds, int64(nanos)).UTC().Format(time.RFC3339Nano)))
}
