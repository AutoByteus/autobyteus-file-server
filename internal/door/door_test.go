package door

import (
	"bufio"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/AutoByteus/autobyteus-file-server/internal/nfstest"
	"github.com/AutoByteus/autobyteus-file-server/internal/xdr"
)

const token = "0123456789abcdef0123456789abcdef"

func open(t *testing.T, hold time.Duration) *Door {
	t.Helper()
	d, err := New(token, 0)
	if err != nil {
		t.Fatal(err)
	}
	d.hold = hold
	go d.Serve()
	t.Cleanup(d.Close)
	return d
}

// system connects as the operating system's file client does.
func system(t *testing.T, d *Door) *nfstest.Client {
	t.Helper()
	conn, err := net.Dial("tcp", d.listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return nfstest.New(conn, 501)
}

// far is the storage side of a stream.
type far struct {
	conn net.Conn
	in   *bufio.Reader
}

func attach(t *testing.T, d *Door) *far {
	t.Helper()
	near, other := net.Pipe()
	d.Attach(near)
	t.Cleanup(func() { other.Close() })
	return &far{other, bufio.NewReader(other)}
}

func (f *far) call(t *testing.T) xdr.Call {
	t.Helper()
	call, ok := f.receive(5 * time.Second)
	if !ok {
		t.Fatal("no call arrived")
	}
	return call
}

func (f *far) receive(within time.Duration) (xdr.Call, bool) {
	f.conn.SetReadDeadline(time.Now().Add(within))
	record, err := xdr.ReadRecord(f.in)
	if err != nil {
		return xdr.Call{}, false
	}
	return xdr.ParseCall(record)
}

func (f *far) answer(t *testing.T, number, value uint32) {
	t.Helper()
	if err := xdr.WriteRecord(f.conn, xdr.Reply(number).Uint32(0).Uint32(value).Bytes()); err != nil {
		t.Fatal(err)
	}
}

func attributesOf(xid uint32, c *nfstest.Client) []byte {
	return c.Record(xid, xdr.ProgramNFS, 1, func(w *xdr.Writer) { w.Opaque([]byte("handle")) })
}

func reply(t *testing.T, c *nfstest.Client, within time.Duration) (uint32, uint32) {
	t.Helper()
	xid, result, err := c.Receive(within)
	if err != nil {
		t.Fatal(err)
	}
	return xid, result.Uint32()
}

func TestAMountNeedsTheTokenAndTakesItOnce(t *testing.T) {
	d := open(t, time.Second)
	stream := attach(t, d)
	mount := func(c *nfstest.Client, path string) {
		c.Send(c.Record(1, xdr.ProgramMount, xdr.ProcedureMount, func(w *xdr.Writer) { w.String(path) }))
	}
	refused := func(c *nfstest.Client) {
		t.Helper()
		if _, status := reply(t, c, 2*time.Second); status != 13 {
			t.Fatalf("status %d", status)
		}
	}
	guess := system(t, d)
	mount(guess, "/ffffffffffffffffffffffffffffffff")
	refused(guess)

	first := system(t, d)
	mount(first, "/"+token)
	call := stream.call(t)
	if call.Program != xdr.ProgramMount {
		t.Fatalf("program %d", call.Program)
	}
	second := system(t, d)
	mount(second, "/"+token)
	refused(second)
	if _, ok := stream.receive(200 * time.Millisecond); ok {
		t.Fatal("a refused mount reached the storage computer")
	}
}

func TestOnlyTheLoopbackAddressListens(t *testing.T) {
	d := open(t, time.Second)
	if address := d.listener.Addr().(*net.TCPAddr); !address.IP.IsLoopback() {
		t.Fatalf("listens on %s", address)
	}
}

func TestCallsAreHeldAndSentAgainOverTheNewStream(t *testing.T) {
	d := open(t, 2*time.Second)
	first := attach(t, d)
	c := system(t, d)
	c.Send(attributesOf(70, c))
	before := first.call(t)
	first.conn.Close()

	c.Send(attributesOf(71, c)) // arrives while there is no stream
	time.Sleep(100 * time.Millisecond)
	second := attach(t, d)
	again, later := second.call(t), second.call(t)
	if again.XID != before.XID || later.XID == again.XID {
		t.Fatalf("numbers %d, then %d and %d", before.XID, again.XID, later.XID)
	}
	second.answer(t, later.XID, 2)
	second.answer(t, again.XID, 1)
	if xid, value := reply(t, c, time.Second); xid != 71 || value != 0 {
		t.Fatalf("reply %d %d", xid, value)
	}
	if xid, _ := reply(t, c, time.Second); xid != 70 {
		t.Fatalf("reply %d", xid)
	}
}

func TestCallsFailOnceThereWasNoStreamForTooLong(t *testing.T) {
	d := open(t, 300*time.Millisecond)
	stream := attach(t, d)
	c := system(t, d)
	c.Send(attributesOf(5, c))
	stream.call(t)
	stream.conn.Close()

	started := time.Now()
	xid, status := reply(t, c, 3*time.Second)
	if xid != 5 || status != xdr.StatusIO || time.Since(started) < 250*time.Millisecond {
		t.Fatalf("reply %d %d after %v", xid, status, time.Since(started))
	}
	// From then on the answer is immediate, until a stream is there.
	started = time.Now()
	c.Send(attributesOf(6, c))
	if xid, status = reply(t, c, time.Second); xid != 6 || status != xdr.StatusIO || time.Since(started) > 200*time.Millisecond {
		t.Fatalf("reply %d %d after %v", xid, status, time.Since(started))
	}
	back := attach(t, d)
	c.Send(attributesOf(7, c))
	call := back.call(t)
	back.answer(t, call.XID, 9)
	if xid, status = reply(t, c, time.Second); xid != 7 || status != 0 {
		t.Fatalf("reply %d %d", xid, status)
	}
}

func TestAStreamThatComesAndGoesDoesNotHoldCallsForEver(t *testing.T) {
	d := open(t, 500*time.Millisecond)
	stream := attach(t, d)
	c := system(t, d)
	c.Send(attributesOf(8, c))
	stream.call(t)
	stream.conn.Close()

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
			}
			near, other := net.Pipe()
			d.Attach(near)
			time.Sleep(50 * time.Millisecond)
			other.Close()
		}
	}()
	started := time.Now()
	if xid, status := reply(t, c, 3*time.Second); xid != 8 || status != xdr.StatusIO || time.Since(started) > 1500*time.Millisecond {
		t.Fatalf("reply %d %d after %v", xid, status, time.Since(started))
	}
}

func TestACallTheSystemSendsAgainGoesOnce(t *testing.T) {
	d := open(t, time.Second)
	stream := attach(t, d)
	c := system(t, d)
	c.Send(attributesOf(9, c))
	c.Send(attributesOf(9, c))
	call := stream.call(t)
	if _, ok := stream.receive(200 * time.Millisecond); ok {
		t.Fatal("sent twice")
	}
	stream.answer(t, call.XID, 1)
	if xid, _ := reply(t, c, time.Second); xid != 9 {
		t.Fatalf("reply %d", xid)
	}
}

func TestOnlySoMuchIsOnTheWayAtOnce(t *testing.T) {
	d := open(t, time.Minute)
	stream := attach(t, d)
	c := system(t, d)
	const reads = 40
	go func() {
		for i := range uint32(reads) {
			c.Send(c.Record(100+i, xdr.ProgramNFS, 6, func(w *xdr.Writer) {
				w.Opaque([]byte("handle")).Uint64(0).Uint32(1 << 20)
			}))
		}
	}()
	var arrived []xdr.Call
	for {
		call, ok := stream.receive(500 * time.Millisecond)
		if !ok {
			break
		}
		arrived = append(arrived, call)
	}
	// Each read asks for 1 MB: at 16 MB the door stops reading.
	if len(arrived) < 15 || len(arrived) > 17 {
		t.Fatalf("%d reads on the way", len(arrived))
	}
	seen := len(arrived)
	for len(arrived) > 0 {
		stream.answer(t, arrived[0].XID, 0)
		arrived = arrived[1:]
		if xid, _ := reply(t, c, time.Second); xid < 100 {
			t.Fatal("unknown reply " + strconv.Itoa(int(xid)))
		}
		if seen < reads {
			if call, ok := stream.receive(10 * time.Millisecond); ok {
				arrived = append(arrived, call)
				seen++
			}
		}
	}
	if seen != reads {
		t.Fatalf("%d of %d reads arrived", seen, reads)
	}
}
