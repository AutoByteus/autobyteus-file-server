package door

import (
	"net"
	"sync"

	"github.com/AutoByteus/autobyteus-file-server/internal/xdr"
)

// link is one stream to the storage computer. Records are queued and written by its own goroutine, so that a slow stream
// holds up no one who holds the door's lock. The queue is bounded by the door's window.
type link struct {
	conn net.Conn

	mu     sync.Mutex
	queue  [][]byte
	closed bool
	wake   chan struct{}
}

func newLink(conn net.Conn) *link { return &link{conn: conn, wake: make(chan struct{}, 1)} }

func (l *link) send(record []byte) {
	l.mu.Lock()
	l.queue = append(l.queue, record)
	l.mu.Unlock()
	l.signal()
}

func (l *link) signal() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

func (l *link) close() {
	l.mu.Lock()
	l.closed, l.queue = true, nil
	l.mu.Unlock()
	l.signal()
	l.conn.Close()
}

// write sends what is queued until the link is closed or breaks.
func (l *link) write() {
	for range l.wake {
		for {
			l.mu.Lock()
			queue, closed := l.queue, l.closed
			l.queue = nil
			l.mu.Unlock()
			if closed {
				return
			}
			if len(queue) == 0 {
				break
			}
			for _, record := range queue {
				if xdr.WriteRecord(l.conn, record) != nil {
					l.conn.Close() // the reader then ends the link
					return
				}
			}
		}
	}
}
