// Package share serves one folder: whether it is there, the identities of its files, its open files, and when what was
// written reaches the disk. It knows nothing of the protocol that asks it.
package share

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/AutoByteus/autobyteus-file-server/internal/folder"
)

// State is whether the folder can be used now.
type State string

const (
	OK         State = "ok"
	DiskAway   State = "diskAway"
	NotAllowed State = "notAllowed"
	FolderGone State = "folderGone"
)

// Status is what the share says about itself, at every change.
type Status struct {
	State     State  `json:"state"`
	Disk      string `json:"disk"`
	Mount     string `json:"mount"` // where its disk belongs
	FreeBytes uint64 `json:"freeBytes"`
	SizeBytes uint64 `json:"sizeBytes"`
	Volume    string `json:"volume"`
}

// Options say which folder is shared.
type Options struct {
	Folder string // a full path
	Volume string // the lasting identity of its disk; no other disk is served in its place
	Secret []byte // signs file handles, so that they stay good after this program starts again
	Make   bool   // make the folder if it is new, once
}

// Share is one shared folder.
type Share struct {
	system *folder.System
	folder string
	volume string
	secret []byte

	mu       sync.Mutex
	root     *os.Root // nil while the folder cannot be used
	rootInfo fs.FileInfo
	status   Status
	mayMake  bool

	ids       *identities
	verifiers *verifiers
	files     *fileCache
	lists     *listCache
	dirty     *dirtyFiles
}

// New prepares a share. Look opens it.
func New(system *folder.System, options Options) (*Share, error) {
	if !filepath.IsAbs(options.Folder) || options.Volume == "" || len(options.Secret) < 16 {
		return nil, errors.New("a share needs a full path, the identity of its disk and a secret")
	}
	return &Share{
		system: system, folder: filepath.Clean(options.Folder), volume: options.Volume, secret: options.Secret,
		mayMake: options.Make, status: Status{State: DiskAway, Volume: options.Volume},
		ids: newIdentities(), files: newFileCache(64), lists: newListCache(), dirty: newDirtyFiles(), verifiers: newVerifiers(),
	}, nil
}

// Watch writes what waits to the disk and watches the folder until the context ends. It reports the status at the start
// and at every change. Opening the folder may wait for the user's answer to a question of macOS.
func (s *Share) Watch(ctx context.Context, report func(Status)) {
	last := s.Look()
	report(last)
	flush := time.NewTicker(500 * time.Millisecond)
	look := time.NewTicker(time.Second)
	defer flush.Stop()
	defer look.Stop()
	for {
		select {
		case <-ctx.Done():
			s.Close()
			return
		case <-flush.C:
			s.Flush()
		case <-look.C:
			if now := s.Look(); differs(last, now) {
				last = now
				report(now)
			}
		}
	}
}

// Free space changes with every write; a small change is not worth a line.
func differs(a, b Status) bool {
	moved := max(a.FreeBytes, b.FreeBytes)-min(a.FreeBytes, b.FreeBytes) >= 10<<20
	return a.State != b.State || a.Disk != b.Disk || a.Mount != b.Mount || a.SizeBytes != b.SizeBytes || moved
}

// Close writes what waits and lets the folder go.
func (s *Share) Close() {
	s.Flush()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.release()
}

// Look finds out whether the folder can be used, and opens it when it can be used again.
func (s *Share) Look() Status {
	s.mu.Lock()
	root, info, known := s.root, s.rootInfo, s.status
	s.mu.Unlock()

	if root != nil {
		if now, err := os.Stat(s.folder); err == nil && os.SameFile(now, info) && s.system.Attached(s.volume) {
			state := readable(root)
			if state == OK {
				return s.settle(root, info, s.measured(known))
			}
			known.State = state
			return s.settle(nil, nil, known)
		}
	}

	status := Status{State: DiskAway, Disk: known.Disk, Mount: known.Mount, SizeBytes: known.SizeBytes, Volume: s.volume}
	place, err := s.system.Locate(s.folder)
	if err != nil {
		return s.settle(nil, nil, status)
	}
	if !place.Present || place.Volume != s.volume || !s.system.Attached(s.volume) {
		if status.Mount == "" {
			status.Mount, status.Disk = place.Mount, place.Disk
			if place.Present { // another disk is mounted there, or the folder's own disk is not where it was
				status.Disk = filepath.Base(place.Mount)
			}
		}
		return s.settle(nil, nil, status)
	}
	status.Disk, status.Mount = place.Disk, place.Mount

	opened, openedInfo, state := s.open()
	status.State = state
	if state != OK {
		return s.settle(nil, nil, status)
	}
	s.ids.use(place.Type, openedInfo)
	return s.settle(opened, openedInfo, s.measured(status))
}

// open opens the folder, making it first when it is new.
func (s *Share) open() (*os.Root, fs.FileInfo, State) {
	s.mu.Lock()
	mayMake := s.mayMake
	s.mu.Unlock()
	if mayMake {
		if err := os.MkdirAll(s.folder, 0o755); err != nil {
			return nil, nil, stateOf(err)
		}
	}
	root, err := os.OpenRoot(s.folder)
	if err != nil {
		return nil, nil, stateOf(err)
	}
	info, err := root.Stat(".")
	if err == nil && !info.IsDir() {
		err = fs.ErrNotExist
	}
	state := OK
	if err != nil {
		state = stateOf(err)
	} else {
		state = readable(root)
	}
	if state != OK {
		root.Close()
		return nil, nil, state
	}
	return root, info, OK
}

// readable lists the folder: macOS may refuse that although the folder can be opened.
func readable(root *os.Root) State {
	dir, err := root.Open(".")
	if err != nil {
		return stateOf(err)
	}
	defer dir.Close()
	if _, err := dir.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
		return stateOf(err)
	}
	return OK
}

func stateOf(err error) State {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return NotAllowed
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return FolderGone
	}
	return DiskAway
}

func (s *Share) measured(status Status) Status {
	status.State = OK
	if free, total, err := s.system.Space(s.folder); err == nil {
		status.FreeBytes, status.SizeBytes = free, total
	}
	return status
}

// settle keeps what was found. A folder that cannot be used is let go, so that its disk can be connected again.
func (s *Share) settle(root *os.Root, info fs.FileInfo, status Status) Status {
	if status.State != OK {
		status.FreeBytes = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if root != s.root {
		s.release()
		s.root, s.rootInfo = root, info
	}
	if root != nil {
		s.mayMake = false
	}
	s.status = status
	return status
}

// release closes the folder and every file in it; the caller holds the lock.
func (s *Share) release() {
	s.files.dropAll()
	s.lists.clear()
	if s.root != nil {
		s.root.Close()
		s.root = nil
	}
}

// current is the open folder, or an input/output error while it cannot be used.
func (s *Share) current() (*os.Root, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root == nil {
		return nil, syscall.EIO
	}
	return s.root, nil
}
