package nfs

import (
	"github.com/AutoByteus/autobyteus-file-server/internal/share"
	"github.com/AutoByteus/autobyteus-file-server/internal/xdr"
)

// request is one NFS call being answered.
type request struct {
	server  *Server
	opening Opening
	args    *xdr.Reader
	out     *xdr.Writer
	garbled bool // the arguments could not be read
}

const maxHandle = 64

type procedure struct {
	run     func(*request)
	changes bool // done once, however often it arrives
}

var procedures = [22]procedure{
	1:  {run: (*request).getAttributes},
	2:  {run: (*request).setAttributes, changes: true},
	3:  {run: (*request).lookup},
	4:  {run: (*request).access},
	5:  {run: (*request).readLink},
	6:  {run: (*request).readFile},
	7:  {run: (*request).write},
	8:  {run: (*request).create, changes: true},
	9:  {run: (*request).makeFolder, changes: true},
	10: {run: (*request).makeLink, changes: true},
	11: {run: (*request).makeNode, changes: true},
	12: {run: (*request).remove, changes: true},
	13: {run: (*request).removeFolder, changes: true},
	14: {run: (*request).rename, changes: true},
	15: {run: (*request).hardLink, changes: true},
	16: {run: (*request).readDirectory},
	17: {run: (*request).readDirectoryPlus},
	18: {run: (*request).fsStat},
	19: {run: (*request).fsInfo},
	20: {run: (*request).pathConf},
	21: {run: (*request).commit},
}

// node is the file a handle among the arguments names.
func (r *request) node() (share.Node, error) {
	handle := r.args.Opaque(maxHandle)
	if !r.args.OK() {
		return share.Node{}, share.ErrStale
	}
	return r.server.share.Find(handle)
}

// read says whether all arguments were there.
func (r *request) read() bool {
	if !r.args.OK() {
		r.garbled = true
	}
	return !r.garbled
}

// status writes the status of the call and says whether it failed.
func (r *request) status(err error) bool {
	r.out.Uint32(status(err))
	return err != nil
}

// after writes post_op_attr: the node's attributes as they are now, if it is still there.
func (r *request) after(node share.Node) {
	if node.Info == nil {
		r.out.Bool(false)
		return
	}
	now, err := r.server.share.Refresh(node)
	if err != nil {
		r.out.Bool(false)
		return
	}
	r.out.Bool(true)
	writeAttributes(r.out, now, r.opening)
}

// changed writes wcc_data: the node's size and times before the call, and its attributes now.
func (r *request) changed(before share.Node) {
	if before.Info == nil {
		r.out.Bool(false).Bool(false)
		return
	}
	_, modified, changed := share.Times(before.Info)
	r.out.Bool(true).Uint64(uint64(before.Info.Size()))
	writeTime(r.out, modified)
	writeTime(r.out, changed)
	r.after(before)
}
