package door

import (
	"time"

	"github.com/AutoByteus/autobyteus-file-server/internal/xdr"
)

// The answers kept at once; one more empties the memory.
const mostAnswers = 1024

// repeated answers the question what a file is like (GETATTR) again when the storage computer answered the same one a
// moment ago. macOS, told to remember no files, asks it at every read of a program: without this a large file read in
// small pieces takes a journey to the storage computer for each piece.
//
// An answer from before this computer's own change must never be given: the system would take back its own save. The
// storage computer works on several calls at once, so such an answer can also arrive after the change's answer.
// Therefore an answer is kept only if no change was without an answer when its question was sent, and none has been
// sent since.
//
// The door's lock guards it.
type repeated struct {
	keep     time.Duration // how long an answer is given again; 0: nothing is kept
	answers  map[string]answer
	changes  uint64 // changes sent so far
	changing int    // changes without an answer
}

type answer struct {
	reply []byte
	until time.Time
}

// asked is what is remembered about a call while it is on its way.
type asked struct {
	change   bool
	question string // the call without its number; empty if its answer is not to be kept
	changes  uint64 // changes sent before it
}

// find gives the reply to a call, under that call's number, if the same account asked the same just now.
func (r *repeated) find(header xdr.Call, record []byte) []byte {
	if r.keep == 0 || !isQuestion(header) {
		return nil
	}
	a, ok := r.answers[string(record[4:])]
	if !ok || !time.Now().Before(a.until) {
		return nil
	}
	reply := append([]byte(nil), a.reply...)
	xdr.SetXID(reply, header.XID)
	return reply
}

// sent notes a call that goes to the storage computer.
func (r *repeated) sent(header xdr.Call, record []byte) asked {
	if mayChange(header) {
		r.changes++
		r.changing++
		clear(r.answers)
		return asked{change: true}
	}
	if r.keep == 0 || !isQuestion(header) || r.changing > 0 {
		return asked{}
	}
	return asked{question: string(record[4:]), changes: r.changes}
}

// answered notes that a call got its answer; reply is nil if it failed without one.
func (r *repeated) answered(a asked, reply []byte) {
	if a.change {
		r.changing--
		return
	}
	if a.question == "" || a.changes != r.changes || !xdr.Succeeded(reply) {
		return
	}
	if len(r.answers) >= mostAnswers {
		clear(r.answers)
	}
	r.answers[a.question] = answer{append([]byte(nil), reply...), time.Now().Add(r.keep)}
}

// The procedures of the file program that change nothing: NULL, GETATTR, LOOKUP, ACCESS, READLINK, READ, READDIR,
// READDIRPLUS, FSSTAT, FSINFO and PATHCONF. Every other one may change something.
var changesNothing = map[uint32]bool{
	0: true, 1: true, 3: true, 4: true, 5: true, 6: true, 16: true, 17: true, 18: true, 19: true, 20: true,
}

func mayChange(header xdr.Call) bool {
	return header.Program == xdr.ProgramNFS && !changesNothing[header.Procedure]
}

func isQuestion(header xdr.Call) bool {
	const procedureGetAttributes = 1
	return header.Program == xdr.ProgramNFS && header.Procedure == procedureGetAttributes
}
