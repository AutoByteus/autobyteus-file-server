// Package door is the private local port through which this computer's operating system reaches a connected share. It
// carries each call over one stream to the storage computer. While the stream is gone it holds calls for a short time,
// then answers each with an input/output error at once, so that nothing hangs and the mount itself never breaks. It may
// answer a question about a file again for a moment (repeated.go).
package door

import (
	"bufio"
	"errors"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/AutoByteus/autobyteus-file-server/internal/xdr"
)

// Limits of the door.
const (
	// How long calls wait for a new stream after one is lost.
	holdFor = 5 * time.Second
	// At most this much is on its way, a call and its answer together: the far side can then always read, and a ping
	// never waits behind data. Reading goes on below the lower mark.
	windowFull = 16 << 20
	windowOpen = 8 << 20
)

// MNT3ERR_ACCES, the answer to a mount without the token: the system's mount command then fails at once.
const statusAccess = 13

// Door is one connected share's local port.
type Door struct {
	token    string
	hold     time.Duration
	listener net.Listener
	stop     chan struct{}

	mu       sync.Mutex
	room     *sync.Cond // signalled when less is on its way
	stream   *link      // nil while there is none
	lostAt   time.Time  // since when calls have had no answer; zero while they have
	pending  map[uint32]*call
	numbers  map[clientCall]uint32
	next     uint32
	waiting  int // bytes on their way
	repeated repeated
	mounted  bool
	closed   bool
}

// client is one connection of the operating system.
type client struct {
	conn    net.Conn
	writing sync.Mutex
}

func (c *client) send(record []byte) {
	c.writing.Lock()
	defer c.writing.Unlock()
	if xdr.WriteRecord(c.conn, record) != nil {
		c.conn.Close()
	}
}

type clientCall struct{ program, xid uint32 }

type call struct {
	from   *client
	header xdr.Call // for the answer of a failure
	record []byte   // with the door's number, to be sent again
	weight int
	asked  asked
}

// New opens a door on the loopback address. The operating system mounts it with the token, once. For keep, the door
// itself answers a question about a file that was answered just now; 0 asks the storage computer every time.
func New(token string, keep time.Duration) (*Door, error) {
	if len(token) < 16 {
		return nil, errors.New("the token is too short")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	d := &Door{
		token: token, hold: holdFor, listener: listener, stop: make(chan struct{}),
		lostAt: time.Now(), pending: map[uint32]*call{}, numbers: map[clientCall]uint32{},
		repeated: repeated{keep: keep, answers: map[string]answer{}},
	}
	d.room = sync.NewCond(&d.mu)
	return d, nil
}

// Port is where the operating system connects.
func (d *Door) Port() int { return d.listener.Addr().(*net.TCPAddr).Port }

// Serve takes the operating system's connections until the door is closed.
func (d *Door) Serve() {
	go d.sweep()
	for {
		conn, err := d.listener.Accept()
		if err != nil {
			return
		}
		go d.read(&client{conn: conn})
	}
}

// Close ends the door; calls still waiting get their connections closed.
func (d *Door) Close() {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	stream := d.stream
	d.stream = nil
	d.room.Broadcast()
	d.mu.Unlock()
	close(d.stop)
	d.listener.Close()
	if stream != nil {
		stream.close()
	}
}

// Attach makes a stream the one calls go over, in place of any before, and sends the waiting calls again.
func (d *Door) Attach(conn net.Conn) {
	stream := newLink(conn)
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		conn.Close()
		return
	}
	before := d.stream
	d.stream = stream
	// A stream that comes and goes without answering does not start the hold again.
	if len(d.pending) == 0 {
		d.lostAt = time.Time{}
	}
	numbers := make([]uint32, 0, len(d.pending))
	for number := range d.pending {
		numbers = append(numbers, number)
	}
	slices.Sort(numbers)
	for _, number := range numbers {
		stream.send(d.pending[number].record)
	}
	d.mu.Unlock()
	if before != nil {
		before.close()
	}
	go stream.write()
	go d.answers(stream)
}

// answers hands the replies of a stream to the connections their calls came from.
func (d *Door) answers(stream *link) {
	in := bufio.NewReaderSize(stream.conn, 1<<20)
	for {
		record, err := xdr.ReadRecord(in)
		if err != nil {
			break
		}
		number, ok := xdr.XID(record)
		if !ok {
			break
		}
		d.mu.Lock()
		c := d.take(number, record)
		d.lostAt = time.Time{}
		d.mu.Unlock()
		if c != nil {
			xdr.SetXID(record, c.header.XID)
			c.from.send(record)
		}
	}
	stream.close()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stream == stream {
		d.stream = nil
		if d.lostAt.IsZero() {
			d.lostAt = time.Now()
		}
	}
}

// take removes a waiting call, with its reply or with nil for one that failed; the caller holds the lock.
func (d *Door) take(number uint32, reply []byte) *call {
	c, ok := d.pending[number]
	if !ok {
		return nil
	}
	d.repeated.answered(c.asked, reply)
	delete(d.pending, number)
	delete(d.numbers, clientCall{c.header.Program, c.header.XID})
	d.waiting -= c.weight
	if d.waiting < windowOpen {
		d.room.Broadcast()
	}
	return c
}

// read takes the calls of one connection.
func (d *Door) read(from *client) {
	defer from.conn.Close()
	in := bufio.NewReaderSize(from.conn, 1<<20)
	for {
		record, err := xdr.ReadRecord(in)
		if err != nil {
			return
		}
		header, ok := xdr.ParseCall(record)
		if !ok {
			return
		}
		if !d.admit(header) {
			from.send(xdr.Failure(header, statusAccess))
			continue
		}
		if reply := d.forward(from, header, record); reply != nil {
			from.send(reply)
		}
	}
}

// admit lets a mount through only with the token, and only once.
func (d *Door) admit(header xdr.Call) bool {
	if header.Program != xdr.ProgramMount || header.Procedure != xdr.ProcedureMount {
		return true
	}
	path := xdr.NewReader(header.Args).String(1024)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.mounted || path != "/"+d.token {
		return false
	}
	d.mounted = true
	return true
}

// forward sends a call on its way under the door's own number, and waits while too much is on its way. It gives the
// answer to send when the call does not go: the one just given to the same question, or a failure.
func (d *Door) forward(from *client, header xdr.Call, record []byte) []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	key := clientCall{header.Program, header.XID}
	if number, again := d.numbers[key]; again {
		d.pending[number].from = from // sent again by the operating system: the first one is on its way
		return nil
	}
	if reply := d.repeated.find(header, record); reply != nil {
		return reply
	}
	if d.stream == nil && time.Since(d.lostAt) > d.hold {
		return xdr.Failure(header, xdr.StatusIO)
	}
	d.next++
	number := d.next
	weight := len(record) + answerSize(header)
	asked := d.repeated.sent(header, record)
	header.Args, header.Credential = nil, nil
	xdr.SetXID(record, number)
	d.pending[number] = &call{from: from, header: header, record: record, weight: weight, asked: asked}
	d.numbers[key] = number
	d.waiting += weight
	if d.stream != nil {
		d.stream.send(record)
	}
	if d.waiting > windowFull {
		for d.waiting >= windowOpen && !d.closed {
			d.room.Wait()
		}
	}
	return nil
}

// answerSize is how large the answer may be: what a read asks for, and little for everything else.
func answerSize(header xdr.Call) int {
	const procedureRead = 6
	if header.Program != xdr.ProgramNFS || header.Procedure != procedureRead {
		return 1 << 10
	}
	r := xdr.NewReader(header.Args)
	r.Opaque(64)
	r.Uint64()
	count := r.Uint32()
	if !r.OK() {
		return 1 << 10
	}
	return int(min(count, 1<<20))
}

// sweep fails the waiting calls once there has been no stream for too long.
func (d *Door) sweep() {
	tick := time.NewTicker(min(250*time.Millisecond, d.hold/2))
	defer tick.Stop()
	for {
		select {
		case <-d.stop:
			return
		case <-tick.C:
		}
		var failed []*call
		d.mu.Lock()
		if d.stream == nil && time.Since(d.lostAt) > d.hold {
			numbers := make([]uint32, 0, len(d.pending))
			for number := range d.pending {
				numbers = append(numbers, number)
			}
			slices.Sort(numbers)
			for _, number := range numbers {
				failed = append(failed, d.take(number, nil))
			}
		}
		d.mu.Unlock()
		for _, c := range failed {
			c.from.send(xdr.Failure(c.header, xdr.StatusIO))
		}
	}
}
