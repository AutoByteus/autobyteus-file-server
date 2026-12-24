package xdr

import "encoding/binary"

// The programs, versions and authentication this product speaks.
const (
	ProgramNFS   = 100003
	ProgramMount = 100005
	Version3     = 3

	AuthSys = 1

	// ProcedureMount is MOUNTPROC3_MNT.
	ProcedureMount = 1
)

// Accept states of a reply (RFC 5531).
const (
	ProgramUnavailable   = 1
	ProgramMismatch      = 2
	ProcedureUnavailable = 3
	GarbageArguments     = 4
)

// StatusIO is NFS3ERR_IO and MNT3ERR_IO.
const StatusIO = 5

// Call is the header of one RPC call and the bytes of its arguments.
type Call struct {
	XID, Program, Version, Procedure uint32
	Flavor                           uint32
	Credential                       []byte
	Args                             []byte
}

// ParseCall reads a record as an RPC version 2 call.
func ParseCall(record []byte) (Call, bool) {
	r := NewReader(record)
	call := Call{XID: r.Uint32()}
	kind, rpc := r.Uint32(), r.Uint32()
	call.Program, call.Version, call.Procedure = r.Uint32(), r.Uint32(), r.Uint32()
	call.Flavor, call.Credential = r.Uint32(), r.Opaque(400)
	r.Uint32()
	r.Opaque(400)
	call.Args = r.Rest()
	return call, r.OK() && kind == 0 && rpc == 2
}

// UnixUser is the user an AUTH_SYS credential names.
func (c Call) UnixUser() (uint32, bool) {
	if c.Flavor != AuthSys {
		return 0, false
	}
	r := NewReader(c.Credential)
	r.Uint32()
	r.Opaque(255)
	uid := r.Uint32()
	return uid, r.OK()
}

// SetXID renumbers a call or a reply in place.
func SetXID(record []byte, xid uint32) { binary.BigEndian.PutUint32(record, xid) }

// XID is the number of a call or a reply; false for a record too short to have one.
func XID(record []byte) (uint32, bool) {
	if len(record) < 4 {
		return 0, false
	}
	return binary.BigEndian.Uint32(record), true
}

func reply(xid, accept uint32) *Writer {
	w := &Writer{b: make([]byte, 0, 128)}
	// xid, REPLY, MSG_ACCEPTED, an empty verifier, the accept state.
	return w.Uint32(xid).Uint32(1).Uint32(0).Uint32(0).Uint32(0).Uint32(accept)
}

// Reply starts a successful reply; the results follow.
func Reply(xid uint32) *Writer { return reply(xid, 0) }

// Succeeded says whether a reply, as Reply starts it, answers an NFS call with success.
func Succeeded(reply []byte) bool {
	r := NewReader(reply)
	r.Fixed(20) // the number, REPLY, MSG_ACCEPTED, the empty verifier
	accept, status := r.Uint32(), r.Uint32()
	return r.OK() && accept == 0 && status == 0
}

// Refuse is the reply for a call that no program here takes.
func Refuse(xid, accept uint32) []byte {
	w := reply(xid, accept)
	if accept == ProgramMismatch {
		w.Uint32(Version3).Uint32(Version3)
	}
	return w.Bytes()
}

// The number of empty words that follow the status in a failed NFS version 3 reply, per procedure: the absent
// attributes of its "resfail" result (RFC 1813).
var failureWords = [22]int{0, 0, 2, 1, 1, 1, 1, 2, 2, 2, 2, 2, 2, 2, 4, 3, 1, 1, 1, 1, 1, 2}

// Failure is the whole reply of a call that failed with status, shaped as the client expects for that call.
func Failure(call Call, status uint32) []byte {
	switch {
	case call.Program == ProgramNFS && call.Procedure > 0 && int(call.Procedure) < len(failureWords):
		w := Reply(call.XID).Uint32(status)
		for range failureWords[call.Procedure] {
			w.Uint32(0)
		}
		return w.Bytes()
	case call.Program == ProgramMount && call.Procedure == ProcedureMount:
		return Reply(call.XID).Uint32(status).Bytes()
	}
	// The NULL procedures and UMNT have no result that could fail.
	return Reply(call.XID).Bytes()
}
