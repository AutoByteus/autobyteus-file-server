package nfs

import (
	"errors"
	"io/fs"
	"syscall"
	"time"

	"github.com/AutoByteus/autobyteus-file-server/internal/share"
	"github.com/AutoByteus/autobyteus-file-server/internal/xdr"
)

// NFS version 3 statuses used here.
const (
	statusAccess       = 13
	statusNotSynced    = 10002
	statusNotSupported = 10004
	statusTooSmall     = 10005
	statusStale        = 70
	statusIO           = xdr.StatusIO
)

// The system's error numbers differ between macOS and Linux; the protocol's are fixed.
func status(err error) uint32 {
	var no syscall.Errno
	switch {
	case err == nil:
		return 0
	case errors.Is(err, share.ErrStale):
		return statusStale
	case errors.As(err, &no):
		switch no {
		case syscall.EPERM:
			return 1
		case syscall.ENOENT:
			return 2
		case syscall.ENXIO:
			return 6
		case syscall.EACCES:
			return statusAccess
		case syscall.EEXIST:
			return 17
		case syscall.EXDEV:
			return 18
		case syscall.ENODEV:
			return 19
		case syscall.ENOTDIR:
			return 20
		case syscall.EISDIR:
			return 21
		case syscall.EINVAL:
			return 22
		case syscall.EFBIG:
			return 27
		case syscall.ENOSPC:
			return 28
		case syscall.EROFS:
			return 30
		case syscall.EMLINK:
			return 31
		case syscall.ENAMETOOLONG:
			return 63
		case syscall.ENOTEMPTY:
			return 66
		case syscall.EDQUOT:
			return 69
		case syscall.ESTALE:
			return statusStale
		case syscall.ENOSYS, syscall.ENOTSUP:
			return statusNotSupported
		}
		if no == syscall.EOPNOTSUPP {
			return statusNotSupported
		}
		return statusIO
	case errors.Is(err, fs.ErrNotExist):
		return 2
	case errors.Is(err, fs.ErrExist):
		return 17
	}
	// os.Root refuses a path that would lead out of the shared folder with an error of its own.
	var pathError *fs.PathError
	if errors.As(err, &pathError) && pathError.Err.Error() == "path escapes from parent" {
		return statusAccess
	}
	return statusIO
}

// File types of the protocol.
func fileType(mode fs.FileMode) uint32 {
	switch {
	case mode.IsDir():
		return 2
	case mode&fs.ModeSymlink != 0:
		return 5
	case mode&fs.ModeSocket != 0:
		return 6
	case mode&fs.ModeNamedPipe != 0:
		return 7
	case mode&fs.ModeCharDevice != 0:
		return 4
	case mode&fs.ModeDevice != 0:
		return 3
	}
	return 1
}

// The number this file system goes by in the attributes; one share is one file system.
const fileSystemID = 834

func writeTime(w *xdr.Writer, t time.Time) {
	w.Uint32(uint32(t.Unix())).Uint32(uint32(t.Nanosecond()))
}

// writeAttributes writes fattr3. Files appear as the account that uses the folder; the shared folder is private to it.
func writeAttributes(w *xdr.Writer, node share.Node, opening Opening) {
	info := node.Info
	mode := uint32(info.Mode().Perm())
	if info.Mode()&fs.ModeSticky != 0 {
		mode |= 0o1000
	}
	if node.Path == "." {
		mode = 0o700
	}
	w.Uint32(fileType(info.Mode())).Uint32(mode).Uint32(share.Links(info)).Uint32(opening.UID).Uint32(opening.GID)
	w.Uint64(uint64(info.Size())).Uint64(share.BytesUsed(info))
	w.Uint32(0).Uint32(0)
	w.Uint64(fileSystemID).Uint64(node.ID)
	access, modified, changed := share.Times(info)
	writeTime(w, access)
	writeTime(w, modified)
	writeTime(w, changed)
}

// sattr3 decodes the attributes a client sets; the user and the group are read and left.
func readChanges(r *xdr.Reader) share.Changes {
	var changes share.Changes
	if r.Bool() {
		mode := r.Uint32()
		changes.Mode = &mode
	}
	for range 2 {
		if r.Bool() {
			r.Uint32()
		}
	}
	if r.Bool() {
		size := r.Uint64()
		changes.Size = &size
	}
	for _, to := range []*time.Time{&changes.Access, &changes.Modification} {
		switch r.Uint32() {
		case 1:
			*to = time.Now()
		case 2:
			*to = time.Unix(int64(r.Uint32()), int64(r.Uint32()))
		}
	}
	return changes
}
