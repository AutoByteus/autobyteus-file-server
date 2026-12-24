package nfs

import (
	"errors"
	"syscall"

	"github.com/AutoByteus/autobyteus-file-server/internal/share"
)

// How far a written block is on its way to the disk.
const unstable = 0

func (r *request) setAttributes() {
	node, err := r.node()
	changes := readChanges(r.args)
	var guard uint64 // the change time the client expects, when it asks for that
	checked := r.args.Bool()
	if checked {
		guard = r.args.Uint64()
	}
	if !r.read() {
		return
	}
	if err == nil && checked {
		if _, _, changed := share.Times(node.Info); uint64(uint32(changed.Unix()))<<32|uint64(changed.Nanosecond()) != guard {
			r.out.Uint32(statusNotSynced)
			r.changed(node)
			return
		}
	}
	if err == nil {
		err = r.server.share.SetAttributes(node, changes)
	}
	r.status(err)
	r.changed(node)
}

func (r *request) write() {
	node, err := r.node()
	offset, count, stable := r.args.Uint64(), r.args.Uint32(), r.args.Uint32()
	data := r.args.Opaque(maxTransfer)
	if !r.read() {
		return
	}
	data = data[:min(int(count), len(data))]
	if err == nil {
		err = r.server.share.WriteAt(node, data, int64(offset))
	}
	failed := r.status(err)
	r.changed(node)
	if failed {
		return
	}
	// Answered as the client asked: the data is with the system and reaches the disk within a second.
	r.out.Uint32(uint32(len(data))).Uint32(stable).Fixed(r.server.verifier[:])
}

func (r *request) commit() {
	node, err := r.node()
	r.args.Uint64()
	r.args.Uint32()
	if !r.read() {
		return
	}
	if err == nil {
		err = r.server.share.Commit(node)
	}
	failed := r.status(err)
	r.changed(node)
	if !failed {
		r.out.Fixed(r.server.verifier[:])
	}
}

// entry reads diropargs3: a folder and a name in it.
func (r *request) entry() (share.Node, string, error) {
	folder, err := r.node()
	name := r.args.String(4096)
	return folder, name, err
}

// made writes the result of a call that makes a file: its handle and attributes, and the folder's.
func (r *request) made(folder, node share.Node, err error) {
	if !r.status(err) {
		r.out.Bool(true).Opaque(r.server.share.Handle(node))
		r.after(node)
	}
	r.changed(folder)
}

func (r *request) create() {
	folder, name, err := r.entry()
	how := r.args.Uint32()
	var changes share.Changes
	var verifier [8]byte
	switch how {
	case share.Unchecked, share.Guarded:
		changes = readChanges(r.args)
	case share.Exclusive:
		copy(verifier[:], r.args.Fixed(8))
	default:
		r.garbled = true
		return
	}
	if !r.read() {
		return
	}
	var node share.Node
	if err == nil {
		node, err = r.server.share.Create(folder, name, int(how), changes, verifier)
	}
	if errors.Is(err, share.ErrHasContent) {
		err = r.server.marks.lookAgain(r.opening.System, r.opening.Token+" "+node.Key())
	}
	r.made(folder, node, err)
}

func (r *request) makeFolder() {
	folder, name, err := r.entry()
	changes := readChanges(r.args)
	if !r.read() {
		return
	}
	var node share.Node
	if err == nil {
		node, err = r.server.share.MakeFolder(folder, name, changes)
	}
	r.made(folder, node, err)
}

func (r *request) makeLink() {
	folder, name, err := r.entry()
	readChanges(r.args)
	target := r.args.String(4096)
	if !r.read() {
		return
	}
	var node share.Node
	if err == nil {
		node, err = r.server.share.MakeLink(folder, name, target)
	}
	r.made(folder, node, err)
}

// Devices, sockets and pipes are not made in a shared folder.
func (r *request) makeNode() {
	folder, _, err := r.entry()
	if !r.read() {
		return
	}
	if err == nil {
		err = syscall.ENOTSUP
	}
	r.status(err)
	r.changed(folder)
}

func (r *request) remove() { r.removing(false) }

func (r *request) removeFolder() { r.removing(true) }

func (r *request) removing(isFolder bool) {
	folder, name, err := r.entry()
	if !r.read() {
		return
	}
	if err == nil {
		err = r.server.share.Remove(folder, name, isFolder)
	}
	r.status(err)
	r.changed(folder)
}

func (r *request) rename() {
	from, fromName, err := r.entry()
	to, toName, errTo := r.entry()
	if !r.read() {
		return
	}
	if err == nil {
		err = errTo
	}
	if err == nil {
		err = r.server.share.Rename(from, fromName, to, toName)
	}
	r.status(err)
	r.changed(from)
	r.changed(to)
}

func (r *request) hardLink() {
	node, err := r.node()
	folder, name, errFolder := r.entry()
	if !r.read() {
		return
	}
	if err == nil {
		err = errFolder
	}
	if err == nil {
		_, err = r.server.share.MakeHardLink(node, folder, name)
	}
	r.status(err)
	r.after(node)
	r.changed(folder)
}
