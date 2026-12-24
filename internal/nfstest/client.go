// Package nfstest is an NFS version 3 client for tests: it speaks the protocol over a connection, without mounting.
package nfstest

import (
	"bufio"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/AutoByteus/autobyteus-file-server/internal/xdr"
)

// Client makes one call at a time.
type Client struct {
	UID uint32

	mu   sync.Mutex
	conn net.Conn
	in   *bufio.Reader
	xid  uint32
}

// New speaks over conn as the account uid.
func New(conn net.Conn, uid uint32) *Client {
	return &Client{UID: uid, conn: conn, in: bufio.NewReader(conn), xid: 1000}
}

func (c *Client) Close() { c.conn.Close() }

// Record builds the record of one call, with an AUTH_SYS credential.
func (c *Client) Record(xid, program, procedure uint32, args func(*xdr.Writer)) []byte {
	credential := (&xdr.Writer{}).Uint32(0).String("test").Uint32(c.UID).Uint32(20).Uint32(0)
	w := &xdr.Writer{}
	w.Uint32(xid).Uint32(0).Uint32(2).Uint32(program).Uint32(xdr.Version3).Uint32(procedure)
	w.Uint32(xdr.AuthSys).Opaque(credential.Bytes()).Uint32(0).Uint32(0)
	if args != nil {
		args(w)
	}
	return w.Bytes()
}

// Send writes a record; Receive reads the next reply.
func (c *Client) Send(record []byte) error { return xdr.WriteRecord(c.conn, record) }

// Receive gives the number of the next reply and its results.
func (c *Client) Receive(within time.Duration) (uint32, *xdr.Reader, error) {
	c.conn.SetReadDeadline(time.Now().Add(within))
	record, err := xdr.ReadRecord(c.in)
	if err != nil {
		return 0, nil, err
	}
	r := xdr.NewReader(record)
	xid := r.Uint32()
	kind, denied := r.Uint32(), r.Uint32()
	r.Uint32()
	r.Opaque(400)
	accept := r.Uint32()
	if !r.OK() || kind != 1 || denied != 0 {
		return xid, nil, errors.New("not an accepted reply")
	}
	if accept != 0 {
		return xid, nil, &Refused{accept}
	}
	return xid, r, nil
}

// Refused is a reply that no procedure answered.
type Refused struct{ Accept uint32 }

func (r *Refused) Error() string { return "the call was refused" }

// Call makes one call and gives its results.
func (c *Client) Call(program, procedure uint32, args func(*xdr.Writer)) (*xdr.Reader, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.xid++
	if err := c.Send(c.Record(c.xid, program, procedure, args)); err != nil {
		return nil, err
	}
	xid, result, err := c.Receive(30 * time.Second)
	if err == nil && xid != c.xid {
		err = errors.New("a reply to another call")
	}
	return result, err
}

// NFS makes a call of the file program and gives its status.
func (c *Client) NFS(procedure uint32, args func(*xdr.Writer)) (uint32, *xdr.Reader, error) {
	r, err := c.Call(xdr.ProgramNFS, procedure, args)
	if err != nil {
		return 0, nil, err
	}
	status := r.Uint32()
	return status, r, nil
}

// Attributes are the parts of fattr3 the tests look at.
type Attributes struct {
	Type, Mode, Links, UID, GID uint32
	Size, FileID                uint64
	Modified                    time.Time
}

// ReadAttributes decodes fattr3.
func ReadAttributes(r *xdr.Reader) Attributes {
	a := Attributes{Type: r.Uint32(), Mode: r.Uint32(), Links: r.Uint32(), UID: r.Uint32(), GID: r.Uint32(), Size: r.Uint64()}
	r.Uint64()
	r.Uint64()
	r.Uint64()
	a.FileID = r.Uint64()
	r.Uint64()
	a.Modified = time.Unix(int64(r.Uint32()), int64(r.Uint32()))
	r.Uint64()
	return a
}

// PostAttributes decodes post_op_attr.
func PostAttributes(r *xdr.Reader) (Attributes, bool) {
	if !r.Bool() {
		return Attributes{}, false
	}
	return ReadAttributes(r), true
}

// ChangeData skips wcc_data and gives the attributes after the call.
func ChangeData(r *xdr.Reader) (Attributes, bool) {
	if r.Bool() {
		r.Uint64()
		r.Uint64()
		r.Uint64()
	}
	return PostAttributes(r)
}

// Handle is a file's handle.
type Handle []byte

// Mount asks for the handle of the shared folder.
func (c *Client) Mount(path string) (uint32, Handle, error) {
	r, err := c.Call(xdr.ProgramMount, xdr.ProcedureMount, func(w *xdr.Writer) { w.String(path) })
	if err != nil {
		return 0, nil, err
	}
	status := r.Uint32()
	if status != 0 {
		return status, nil, nil
	}
	return 0, Handle(r.Opaque(64)), nil
}

func (c *Client) GetAttributes(h Handle) (uint32, Attributes, error) {
	status, r, err := c.NFS(1, func(w *xdr.Writer) { w.Opaque(h) })
	if err != nil || status != 0 {
		return status, Attributes{}, err
	}
	return 0, ReadAttributes(r), nil
}

func (c *Client) Lookup(folder Handle, name string) (uint32, Handle, Attributes, error) {
	status, r, err := c.NFS(3, func(w *xdr.Writer) { w.Opaque(folder).String(name) })
	if err != nil || status != 0 {
		return status, nil, Attributes{}, err
	}
	h := Handle(r.Opaque(64))
	a, _ := PostAttributes(r)
	return 0, h, a, nil
}

// How a file is created.
const (
	Unchecked = 0
	Guarded   = 1
	Exclusive = 2
)

// Changes writes sattr3; nil leaves an attribute as it is.
func Changes(mode *uint32, size *uint64) func(*xdr.Writer) {
	return func(w *xdr.Writer) {
		w.Bool(mode != nil)
		if mode != nil {
			w.Uint32(*mode)
		}
		w.Bool(false).Bool(false).Bool(size != nil)
		if size != nil {
			w.Uint64(*size)
		}
		w.Uint32(0).Uint32(0)
	}
}

func made(status uint32, r *xdr.Reader, err error) (uint32, Handle, error) {
	if err != nil || status != 0 {
		return status, nil, err
	}
	if !r.Bool() {
		return status, nil, errors.New("no handle for what was made")
	}
	return 0, Handle(r.Opaque(64)), nil
}

func (c *Client) Create(folder Handle, name string, how uint32, mode uint32, verifier uint64) (uint32, Handle, error) {
	return made(c.NFS(8, c.CreateArgs(folder, name, how, mode, verifier)))
}

// CreateAsking is an unchecked create with the size the client names; nil is what an append sends.
func (c *Client) CreateAsking(folder Handle, name string, mode uint32, size *uint64) (uint32, Handle, error) {
	return made(c.NFS(8, func(w *xdr.Writer) {
		w.Opaque(folder).String(name).Uint32(Unchecked)
		Changes(&mode, size)(w)
	}))
}

// CreateArgs are the arguments of CREATE; an unchecked or guarded create asks for an empty file, as clients do.
func (c *Client) CreateArgs(folder Handle, name string, how uint32, mode uint32, verifier uint64) func(*xdr.Writer) {
	return func(w *xdr.Writer) {
		w.Opaque(folder).String(name).Uint32(how)
		if how == Exclusive {
			w.Uint64(verifier)
			return
		}
		empty := uint64(0)
		Changes(&mode, &empty)(w)
	}
}

func (c *Client) MakeFolder(folder Handle, name string) (uint32, Handle, error) {
	mode := uint32(0o755)
	return made(c.NFS(9, func(w *xdr.Writer) { w.Opaque(folder).String(name); Changes(&mode, nil)(w) }))
}

func (c *Client) MakeLink(folder Handle, name, target string) (uint32, Handle, error) {
	return made(c.NFS(10, func(w *xdr.Writer) { w.Opaque(folder).String(name); Changes(nil, nil)(w); w.String(target) }))
}

func (c *Client) ReadLink(h Handle) (uint32, string, error) {
	status, r, err := c.NFS(5, func(w *xdr.Writer) { w.Opaque(h) })
	if err != nil || status != 0 {
		return status, "", err
	}
	PostAttributes(r)
	return 0, r.String(4096), nil
}

func (c *Client) Write(h Handle, offset uint64, data []byte, stable uint32) (uint32, error) {
	status, _, err := c.NFS(7, func(w *xdr.Writer) {
		w.Opaque(h).Uint64(offset).Uint32(uint32(len(data))).Uint32(stable).Opaque(data)
	})
	return status, err
}

func (c *Client) Commit(h Handle) (uint32, error) {
	status, _, err := c.NFS(21, func(w *xdr.Writer) { w.Opaque(h).Uint64(0).Uint32(0) })
	return status, err
}

func (c *Client) Read(h Handle, offset uint64, count uint32) (uint32, []byte, bool, error) {
	status, r, err := c.NFS(6, func(w *xdr.Writer) { w.Opaque(h).Uint64(offset).Uint32(count) })
	if err != nil || status != 0 {
		return status, nil, false, err
	}
	PostAttributes(r)
	r.Uint32()
	end := r.Bool()
	return 0, r.Opaque(1 << 20), end, nil
}

func (c *Client) SetAttributes(h Handle, mode *uint32, size *uint64) (uint32, error) {
	status, _, err := c.NFS(2, func(w *xdr.Writer) { w.Opaque(h); Changes(mode, size)(w); w.Bool(false) })
	return status, err
}

func (c *Client) Remove(folder Handle, name string) (uint32, error) {
	status, _, err := c.NFS(12, func(w *xdr.Writer) { w.Opaque(folder).String(name) })
	return status, err
}

func (c *Client) RemoveFolder(folder Handle, name string) (uint32, error) {
	status, _, err := c.NFS(13, func(w *xdr.Writer) { w.Opaque(folder).String(name) })
	return status, err
}

func (c *Client) Rename(from Handle, fromName string, to Handle, toName string) (uint32, error) {
	status, _, err := c.NFS(14, func(w *xdr.Writer) { w.Opaque(from).String(fromName).Opaque(to).String(toName) })
	return status, err
}

// Entry is one name in a listing.
type Entry struct {
	Name   string
	FileID uint64
	Cookie uint64
}

// ReadDirectory lists one part of a folder with READDIRPLUS, after a cookie; end says there is no more.
func (c *Client) ReadDirectory(folder Handle, after uint64, size uint32) (uint32, []Entry, bool, error) {
	status, r, err := c.NFS(17, func(w *xdr.Writer) { w.Opaque(folder).Uint64(after).Uint64(0).Uint32(size).Uint32(size) })
	if err != nil || status != 0 {
		return status, nil, false, err
	}
	PostAttributes(r)
	r.Uint64()
	var entries []Entry
	for r.Bool() {
		e := Entry{FileID: r.Uint64(), Name: r.String(255), Cookie: r.Uint64()}
		PostAttributes(r)
		if r.Bool() {
			r.Opaque(64)
		}
		entries = append(entries, e)
	}
	end := r.Bool()
	if !r.OK() {
		return 0, nil, false, errors.New("the listing could not be read")
	}
	return 0, entries, end, nil
}

// Names lists a whole folder, without "." and "..".
func (c *Client) Names(folder Handle) ([]string, error) {
	var names []string
	after := uint64(0)
	for {
		status, entries, end, err := c.ReadDirectory(folder, after, 4096)
		if err != nil {
			return nil, err
		}
		if status != 0 {
			return nil, &Failed{status}
		}
		for _, e := range entries {
			if e.Name != "." && e.Name != ".." {
				names = append(names, e.Name)
			}
			after = e.Cookie
		}
		if end {
			return names, nil
		}
	}
}

// Failed is an NFS status other than success.
type Failed struct{ Status uint32 }

func (f *Failed) Error() string { return "the call failed" }
