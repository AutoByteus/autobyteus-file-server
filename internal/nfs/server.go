// Package nfs speaks NFS version 3 and its MOUNT protocol for one share (RFC 1813). Each connection is one computer's
// stream: it starts with the account that may call, the token of its mount and the system of its file client, then
// carries RPC records.
package nfs

import (
	"bufio"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"sync"

	"github.com/AutoByteus/autobyteus-file-server/internal/share"
	"github.com/AutoByteus/autobyteus-file-server/internal/xdr"
)

// Opening is the first line of a connection.
type Opening struct {
	UID    uint32 `json:"uid"` // the account that uses the folder on the connected computer
	GID    uint32 `json:"gid"`
	Token  string `json:"token"`
	System string `json:"system"` // whose file client calls: "darwin" or "linux"
}

// The systems whose file clients may call.
const (
	darwin = "darwin"
	linux  = "linux"
)

// Server answers the calls for one share. It is shared by all connections, so that a call sent again over a new
// connection gets the answer it got before.
type Server struct {
	share    *share.Share
	verifier [8]byte // tells a client that this program started again, so that it sends unwritten data again
	replies  *replies
	marks    *marks
}

func NewServer(s *share.Share) *Server {
	server := &Server{share: s, replies: newReplies(4096), marks: newMarks()}
	rand.Read(server.verifier[:])
	return server
}

// Calls worked on at once for one connection.
const concurrent = 64

// The longest opening line.
const openingLimit = 4096

// Serve answers one connection until it ends.
func (s *Server) Serve(conn net.Conn) {
	defer conn.Close()
	in := bufio.NewReaderSize(conn, 1<<20)
	opening, err := readOpening(in)
	if err != nil {
		return
	}
	var writing sync.Mutex
	var working sync.WaitGroup
	defer working.Wait()
	slots := make(chan struct{}, concurrent)
	for {
		record, err := xdr.ReadRecord(in)
		if err != nil {
			return
		}
		call, ok := xdr.ParseCall(record)
		if !ok {
			return
		}
		slots <- struct{}{}
		working.Add(1)
		go func() {
			defer func() { <-slots; working.Done() }()
			reply := s.answer(call, opening)
			writing.Lock()
			defer writing.Unlock()
			if xdr.WriteRecord(conn, reply) != nil {
				conn.Close()
			}
		}()
	}
}

func readOpening(in *bufio.Reader) (Opening, error) {
	var opening Opening
	line, err := in.ReadSlice('\n')
	if err != nil {
		return opening, err
	}
	if len(line) > openingLimit {
		return opening, errors.New("opening line too long")
	}
	if err := json.Unmarshal(line, &opening); err != nil {
		return opening, err
	}
	if len(opening.Token) < 16 {
		return opening, errors.New("opening without a token")
	}
	if opening.System != darwin && opening.System != linux {
		return opening, errors.New("opening without its system")
	}
	return opening, nil
}

func (s *Server) answer(call xdr.Call, opening Opening) []byte {
	switch call.Program {
	case xdr.ProgramMount:
		if call.Version != xdr.Version3 {
			return xdr.Refuse(call.XID, xdr.ProgramMismatch)
		}
		return s.mount(call, opening)
	case xdr.ProgramNFS:
		if call.Version != xdr.Version3 {
			return xdr.Refuse(call.XID, xdr.ProgramMismatch)
		}
		return s.nfs(call, opening)
	}
	return xdr.Refuse(call.XID, xdr.ProgramUnavailable)
}

func (s *Server) nfs(call xdr.Call, opening Opening) []byte {
	if call.Procedure >= uint32(len(procedures)) {
		return xdr.Refuse(call.XID, xdr.ProcedureUnavailable)
	}
	if call.Procedure == 0 {
		return xdr.Reply(call.XID).Bytes()
	}
	// Only the one account of the connected computer, and its root, which mounts.
	if uid, ok := call.UnixUser(); !ok || (uid != opening.UID && uid != 0) {
		return xdr.Failure(call, statusAccess)
	}
	procedure := procedures[call.Procedure]
	run := func() []byte {
		request := &request{server: s, opening: opening, args: xdr.NewReader(call.Args), out: xdr.Reply(call.XID)}
		procedure.run(request)
		if request.garbled {
			return xdr.Refuse(call.XID, xdr.GarbageArguments)
		}
		return request.out.Bytes()
	}
	if !procedure.changes {
		return run()
	}
	// A call that changes something is done once: the door sends it again after a lost stream, with the same number.
	return s.replies.once(opening.Token+string(binary.BigEndian.AppendUint32(nil, call.XID)), run)
}

// replies remembers the answers to calls that change something.
type replies struct {
	mu     sync.Mutex
	limit  int
	byCall map[string]*answered
	order  []string
}

type answered struct {
	done  chan struct{}
	reply []byte
}

func newReplies(limit int) *replies { return &replies{limit: limit, byCall: map[string]*answered{}} }

// once runs a call, or gives the answer of the run it already had; a call still being worked on is waited for.
func (r *replies) once(call string, run func() []byte) []byte {
	r.mu.Lock()
	if a, ok := r.byCall[call]; ok {
		r.mu.Unlock()
		<-a.done
		return a.reply
	}
	a := &answered{done: make(chan struct{})}
	r.byCall[call] = a
	r.order = append(r.order, call)
	if len(r.order) > r.limit {
		delete(r.byCall, r.order[0])
		r.order = r.order[1:]
	}
	r.mu.Unlock()
	defer close(a.done)
	a.reply = run()
	return a.reply
}
