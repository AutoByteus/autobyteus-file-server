package door

import (
	"testing"
	"time"

	"github.com/AutoByteus/autobyteus-file-server/internal/nfstest"
	"github.com/AutoByteus/autobyteus-file-server/internal/xdr"
)

// keeping opens a door that gives an answer again for keep, with its stream and one program of the system.
func keeping(t *testing.T, keep time.Duration) (*Door, *far, *nfstest.Client) {
	t.Helper()
	d, err := New(token, keep)
	if err != nil {
		t.Fatal(err)
	}
	d.hold = 200 * time.Millisecond
	go d.Serve()
	t.Cleanup(d.Close)
	return d, attach(t, d), system(t, d)
}

// writeTo is a call that changes the file the questions are about.
func writeTo(xid uint32, c *nfstest.Client) []byte {
	return c.Record(xid, xdr.ProgramNFS, 7, func(w *xdr.Writer) { w.Opaque([]byte("handle")) })
}

// result requires the reply to the call xid, successful and with that value.
func result(t *testing.T, c *nfstest.Client, xid, value uint32) {
	t.Helper()
	got, r, err := c.Receive(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if status, v := r.Uint32(), r.Uint32(); got != xid || status != 0 || v != value {
		t.Fatalf("reply %d: status %d, value %d; want reply %d, value %d", got, status, v, xid, value)
	}
}

// asks sends the question under xid and requires that the storage computer gets it; it gives the door's number.
func asks(t *testing.T, stream *far, c *nfstest.Client, xid uint32) uint32 {
	t.Helper()
	c.Send(attributesOf(xid, c))
	call, ok := stream.receive(time.Second)
	if !ok {
		t.Fatalf("call %d was answered by the door", xid)
	}
	return call.XID
}

// answeredByTheDoor sends the question under xid and requires the door's own answer with that value.
func answeredByTheDoor(t *testing.T, stream *far, c *nfstest.Client, xid, value uint32) {
	t.Helper()
	c.Send(attributesOf(xid, c))
	result(t, c, xid, value)
	if _, asked := stream.receive(100 * time.Millisecond); asked {
		t.Fatalf("call %d also reached the storage computer", xid)
	}
}

func TestAQuestionAboutAFileIsAnsweredAgainForAMoment(t *testing.T) {
	_, stream, c := keeping(t, 500*time.Millisecond)
	stream.answer(t, asks(t, stream, c, 1), 7)
	result(t, c, 1, 7)
	// A call that only looks empties nothing, and is not answered by the door itself.
	for _, xid := range []uint32{2, 3} {
		c.Send(c.Record(xid, xdr.ProgramNFS, 3, func(w *xdr.Writer) { w.Opaque([]byte("handle")).String("name") }))
		stream.answer(t, stream.call(t).XID, 0)
		result(t, c, xid, 0)
	}
	answeredByTheDoor(t, stream, c, 4, 7)

	time.Sleep(600 * time.Millisecond)
	stream.answer(t, asks(t, stream, c, 5), 8)
	result(t, c, 5, 8)
	answeredByTheDoor(t, stream, c, 6, 8)
}

func TestAChangeEmptiesWhatTheDoorKeeps(t *testing.T) {
	_, stream, c := keeping(t, time.Minute)
	stream.answer(t, asks(t, stream, c, 1), 1)
	result(t, c, 1, 1)
	c.Send(writeTo(2, c))
	stream.answer(t, stream.call(t).XID, 0)
	result(t, c, 2, 0)
	stream.answer(t, asks(t, stream, c, 3), 3)
	result(t, c, 3, 3)
}

func TestNothingIsKeptWhileAChangeHasNoAnswer(t *testing.T) {
	_, stream, c := keeping(t, time.Minute)
	stream.answer(t, asks(t, stream, c, 1), 1)
	result(t, c, 1, 1)
	c.Send(writeTo(2, c))
	save := stream.call(t)

	stream.answer(t, asks(t, stream, c, 3), 3)
	result(t, c, 3, 3)
	question := asks(t, stream, c, 4)
	stream.answer(t, save.XID, 0)
	result(t, c, 2, 0)
	stream.answer(t, question, 4) // asked before the change had its answer
	result(t, c, 4, 4)

	stream.answer(t, asks(t, stream, c, 5), 5)
	result(t, c, 5, 5)
	answeredByTheDoor(t, stream, c, 6, 5)
}

// The storage computer works on several calls at once: what it said before a save can arrive after the save's answer.
func TestAnAnswerOvertakenByAChangeIsNotRepeated(t *testing.T) {
	_, stream, c := keeping(t, time.Minute)
	c.Send(writeTo(1, c))
	save := stream.call(t)
	question := asks(t, stream, c, 2)
	stream.answer(t, save.XID, 0)
	result(t, c, 1, 0)
	stream.answer(t, question, 2) // looked at before the save was done
	result(t, c, 2, 2)
	asks(t, stream, c, 3)
}

// The other order: the question was on its way before the save was sent, so nothing told it to wait for one.
func TestAnAnswerAskedBeforeAChangeIsNotRepeated(t *testing.T) {
	_, stream, c := keeping(t, time.Minute)
	question := asks(t, stream, c, 1)
	c.Send(writeTo(2, c))
	save := stream.call(t)
	stream.answer(t, save.XID, 0)
	result(t, c, 2, 0)
	stream.answer(t, question, 1) // what the file was like before the save
	result(t, c, 1, 1)
	asks(t, stream, c, 3)
}

func TestAChangeThatFailsIsNoLongerWaitedFor(t *testing.T) {
	d, stream, c := keeping(t, time.Minute)
	c.Send(writeTo(1, c))
	stream.call(t)
	stream.conn.Close()
	if xid, status := reply(t, c, 3*time.Second); xid != 1 || status != xdr.StatusIO {
		t.Fatalf("reply %d %d", xid, status)
	}
	back := attach(t, d)
	back.answer(t, asks(t, back, c, 2), 2)
	result(t, c, 2, 2)
	answeredByTheDoor(t, back, c, 3, 2)
}

func TestAnotherAccountIsNotAnsweredByTheDoor(t *testing.T) {
	d, stream, c := keeping(t, time.Minute)
	stream.answer(t, asks(t, stream, c, 1), 1)
	result(t, c, 1, 1)
	other := system(t, d)
	other.UID = 502
	asks(t, stream, other, 2)
}

func TestAFailedAnswerIsNotKept(t *testing.T) {
	_, stream, c := keeping(t, time.Minute)
	number := asks(t, stream, c, 1)
	const stale = 70
	if err := xdr.WriteRecord(stream.conn, xdr.Reply(number).Uint32(stale).Bytes()); err != nil {
		t.Fatal(err)
	}
	if xid, status := reply(t, c, time.Second); xid != 1 || status != stale {
		t.Fatalf("reply %d %d", xid, status)
	}
	asks(t, stream, c, 2)
}

// As on Linux, which asks only when a program opens a file.
func TestWithNoTimeNothingIsKept(t *testing.T) {
	_, stream, c := keeping(t, 0)
	stream.answer(t, asks(t, stream, c, 1), 1)
	result(t, c, 1, 1)
	asks(t, stream, c, 2)
}
