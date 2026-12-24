package share

import (
	"io/fs"
	"syscall"
)

func deviceOf(info fs.FileInfo) uint64 { return uint64(info.Sys().(*syscall.Stat_t).Dev) }

func inodeOf(info fs.FileInfo) uint64 { return uint64(info.Sys().(*syscall.Stat_t).Ino) }

// Links and BytesUsed are the rest of a file's attributes.
func Links(info fs.FileInfo) uint32 { return uint32(info.Sys().(*syscall.Stat_t).Nlink) }

func BytesUsed(info fs.FileInfo) uint64 { return uint64(info.Sys().(*syscall.Stat_t).Blocks) * 512 }
