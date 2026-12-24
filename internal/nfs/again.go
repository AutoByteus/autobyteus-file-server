package nfs

import (
	"sync"
	"syscall"
	"time"

	"github.com/AutoByteus/autobyteus-file-server/internal/share"
)

// A client creates a file without naming a size when it takes the name to be new. When a file with content is there,
// the client did not know of it and does not empty it: a shorter save would keep the end of that content. So it is
// told once to look again. It then finds the file, and empties it for a save or keeps it for an append.

// How long the create that was told to look again gets the file when it comes again. A current Linux client sends it
// again at once, without looking, and several programs may open one file at the same moment.
const markTime = 10 * time.Second

// marks remembers, in memory only, the creates that were told to look again.
type marks struct {
	mu    sync.Mutex
	lasts time.Duration
	made  map[string]bool
}

func newMarks() *marks { return &marks{lasts: markTime, made: map[string]bool{}} }

// lookAgain answers such a create with the error after which the system's client looks the name up again, or with nil
// when this create was told so already and gets the file. create names the opening and the file.
func (m *marks) lookAgain(system, create string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.made[create] {
		return nil
	}
	m.made[create] = true
	time.AfterFunc(m.lasts, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.made, create)
	})
	// Only this answer makes each system look: the other one reaches the program as an error.
	if system == darwin {
		return syscall.EEXIST
	}
	return share.ErrStale
}
