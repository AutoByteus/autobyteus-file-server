package nfs

import (
	"syscall"

	"github.com/AutoByteus/autobyteus-file-server/internal/share"
)

// The largest read and write offered, and the size the client is asked to prefer.
const (
	maxTransfer       = 1 << 20
	preferredTransfer = 1 << 18
)

func (r *request) getAttributes() {
	node, err := r.node()
	if !r.read() {
		return
	}
	if !r.status(err) {
		writeAttributes(r.out, node, r.opening)
	}
}

func (r *request) lookup() {
	folder, err := r.node()
	name := r.args.String(4096)
	if !r.read() {
		return
	}
	var found share.Node
	if err == nil {
		found, err = r.server.share.Lookup(folder, name)
	}
	if !r.status(err) {
		r.out.Opaque(r.server.share.Handle(found))
		r.after(found)
	}
	r.after(folder)
}

// Permission bits of ACCESS.
const (
	mayRead    = 0x01
	mayLookup  = 0x02
	mayModify  = 0x04
	mayExtend  = 0x08
	mayDelete  = 0x10
	mayExecute = 0x20
)

// The owner's mode bits decide what the client may do.
func (r *request) access() {
	node, err := r.node()
	wanted := r.args.Uint32()
	if !r.read() {
		return
	}
	failed := r.status(err)
	r.after(node)
	if failed {
		return
	}
	mode := node.Info.Mode()
	var may uint32
	if mode&0o400 != 0 || node.Path == "." {
		may |= mayRead
	}
	if mode&0o200 != 0 || node.Path == "." {
		may |= mayModify | mayExtend | mayDelete
	}
	if mode&0o100 != 0 || node.Path == "." {
		if mode.IsDir() {
			may |= mayLookup
		} else {
			may |= mayExecute
		}
	}
	r.out.Uint32(wanted & may)
}

func (r *request) readLink() {
	node, err := r.node()
	if !r.read() {
		return
	}
	target := ""
	if err == nil {
		target, err = r.server.share.ReadLink(node)
	}
	failed := r.status(err)
	r.after(node)
	if !failed {
		r.out.String(target)
	}
}

func (r *request) readFile() {
	node, err := r.node()
	offset, count := r.args.Uint64(), r.args.Uint32()
	if !r.read() {
		return
	}
	var data []byte
	if err == nil {
		buffer := make([]byte, min(count, maxTransfer))
		var n int
		n, err = r.server.share.ReadAt(node, buffer, int64(offset))
		data = buffer[:n]
	}
	if r.status(err) {
		r.after(node)
		return
	}
	now, err := r.server.share.Refresh(node)
	size := node.Info.Size()
	if err == nil {
		size = now.Info.Size()
		r.out.Bool(true)
		writeAttributes(r.out, now, r.opening)
	} else {
		r.out.Bool(false)
	}
	r.out.Uint32(uint32(len(data))).Bool(int64(offset)+int64(len(data)) >= size).Opaque(data)
}

// The bytes of a listing's reply around its entries.
const listingOverhead = 4 + 88 + 8 + 4 + 4

// readEntries writes entries until the reply is as large as the client takes.
func (r *request) readEntries(folder share.Node, after uint64, dirLimit, limit int, plus bool) {
	entries, err := r.server.share.List(folder, after)
	if r.status(err) {
		r.after(folder)
		return
	}
	r.after(folder)
	r.out.Uint64(0) // no cookie verifier: cookies stay right
	used, names, written := listingOverhead, 0, 0
	for _, entry := range entries {
		var node share.Node
		var err error
		switch entry.Cookie {
		case share.SelfCookie:
			node = folder
		case share.ParentCookie:
			node, err = r.server.share.Parent(folder)
		default:
			node, err = r.server.share.Lookup(folder, entry.Name)
		}
		if err != nil {
			continue // removed while being listed
		}
		size := 4 + 8 + 4 + (len(entry.Name)+3)&^3 + 8
		names += size - 4
		if plus {
			size += 4 + 84 + 4 + 4 + maxHandle
		}
		if used+size > limit || plus && names > dirLimit {
			if written == 0 {
				r.tooSmall(folder)
				return
			}
			r.out.Bool(false).Bool(false)
			return
		}
		used += size
		written++
		r.out.Bool(true).Uint64(node.ID).String(entry.Name).Uint64(entry.Cookie)
		if plus {
			r.out.Bool(true)
			writeAttributes(r.out, node, r.opening)
			r.out.Bool(true).Opaque(r.server.share.Handle(node))
		}
	}
	r.out.Bool(false).Bool(true)
}

// tooSmall replaces what was written by the failure that not even one entry fits.
func (r *request) tooSmall(folder share.Node) {
	r.out.Truncate(replyHeader)
	r.out.Uint32(statusTooSmall)
	r.after(folder)
}

// The words of a successful reply before its results.
const replyHeader = 24

func (r *request) readDirectory() {
	folder, err := r.node()
	after := r.args.Uint64()
	r.args.Fixed(8)
	limit := r.args.Uint32()
	if !r.read() {
		return
	}
	if err == nil && !folder.Info.IsDir() {
		err = syscall.ENOTDIR
	}
	if err != nil {
		r.status(err)
		r.after(folder)
		return
	}
	r.readEntries(folder, after, 0, int(min(limit, maxTransfer)), false)
}

func (r *request) readDirectoryPlus() {
	folder, err := r.node()
	after := r.args.Uint64()
	r.args.Fixed(8)
	dirLimit, limit := r.args.Uint32(), r.args.Uint32()
	if !r.read() {
		return
	}
	if err == nil && !folder.Info.IsDir() {
		err = syscall.ENOTDIR
	}
	if err != nil {
		r.status(err)
		r.after(folder)
		return
	}
	r.readEntries(folder, after, int(min(dirLimit, maxTransfer)), int(min(limit, maxTransfer)), true)
}

func (r *request) fsStat() {
	node, err := r.node()
	if !r.read() {
		return
	}
	var room share.Capacity
	if err == nil {
		room, err = r.server.share.Capacity()
	}
	failed := r.status(err)
	r.after(node)
	if failed {
		return
	}
	r.out.Uint64(room.Total).Uint64(room.Free).Uint64(room.Free)
	r.out.Uint64(room.Files).Uint64(room.FreeFiles).Uint64(room.FreeFiles)
	r.out.Uint32(0)
}

// Properties of FSINFO.
const (
	hardLinks      = 0x01
	symbolicLinks  = 0x02
	sameEverywhere = 0x08
	canSetTime     = 0x10
)

func (r *request) fsInfo() {
	node, err := r.node()
	if !r.read() {
		return
	}
	failed := r.status(err)
	r.after(node)
	if failed {
		return
	}
	r.out.Uint32(maxTransfer).Uint32(preferredTransfer).Uint32(4096)
	r.out.Uint32(maxTransfer).Uint32(preferredTransfer).Uint32(4096)
	r.out.Uint32(1 << 16)     // the preferred size of a listing
	r.out.Uint64(1 << 53)     // the largest file
	r.out.Uint32(0).Uint32(1) // times to the nanosecond
	r.out.Uint32(hardLinks | symbolicLinks | sameEverywhere | canSetTime)
}

func (r *request) pathConf() {
	node, err := r.node()
	if !r.read() {
		return
	}
	failed := r.status(err)
	r.after(node)
	if failed {
		return
	}
	r.out.Uint32(32000).Uint32(255)                    // most links, longest name
	r.out.Bool(true).Bool(true).Bool(false).Bool(true) // no truncation, chown restricted, case sensitive, case kept
}
