package share

import (
	"container/list"
	"errors"
	"io/fs"
	"os"
	"sync"
	"syscall"
)

// openFile is a file kept open for reading and writing between calls.
type openFile struct {
	file  *os.File
	users int
	gone  bool // no longer in the cache: the last user closes it
	at    *list.Element
}

// fileCache keeps the files last worked with open. Its lock is held only to look up and to keep count, never during a
// disk operation.
type fileCache struct {
	mu    sync.Mutex
	limit int
	byID  map[uint64]*openFile
	order *list.List // of uint64, the latest first

	// One file at a time may have its mode lifted to be opened for writing.
	lifting map[uint64]*sync.Mutex
}

func newFileCache(limit int) *fileCache {
	return &fileCache{limit: limit, byID: map[uint64]*openFile{}, order: list.New(), lifting: map[uint64]*sync.Mutex{}}
}

func (c *fileCache) take(id uint64) (*openFile, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f, ok := c.byID[id]
	if ok {
		f.users++
		c.order.MoveToFront(f.at)
	}
	return f, ok
}

// keep puts an opened file into the cache, or closes it when another call kept one meanwhile.
func (c *fileCache) keep(id uint64, file *os.File) *openFile {
	c.mu.Lock()
	defer c.mu.Unlock()
	if f, ok := c.byID[id]; ok {
		file.Close()
		f.users++
		return f
	}
	f := &openFile{file: file, users: 1, at: c.order.PushFront(id)}
	c.byID[id] = f
	for c.order.Len() > c.limit {
		c.letGo(c.order.Back().Value.(uint64))
	}
	return f
}

func (c *fileCache) done(f *openFile) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f.users--
	if f.gone && f.users == 0 {
		f.file.Close()
	}
}

// letGo takes a file out of the cache; the caller holds the lock.
func (c *fileCache) letGo(id uint64) {
	f, ok := c.byID[id]
	if !ok {
		return
	}
	delete(c.byID, id)
	c.order.Remove(f.at)
	f.gone = true
	if f.users == 0 {
		f.file.Close()
	}
}

func (c *fileCache) drop(id uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.letGo(id)
}

func (c *fileCache) dropAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.byID {
		c.letGo(id)
	}
}

func (c *fileCache) lock(id uint64) *sync.Mutex {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.lifting[id]
	if !ok {
		m = &sync.Mutex{}
		c.lifting[id] = m
	}
	return m
}

// use gives the node's file, open for the reading or writing asked. The caller calls done when it is finished.
func (s *Share) use(root *os.Root, node Node, write bool) (*os.File, func(), error) {
	if !node.Info.Mode().IsRegular() {
		return nil, nil, syscall.EINVAL // opening a pipe would wait for ever
	}
	if f, ok := s.files.take(node.ID); ok {
		if stillThere(f.file, node.Info) {
			return f.file, func() { s.files.done(f) }, nil
		}
		// Another file has taken its place and, on a disk without lasting numbers, its number.
		s.files.done(f)
		s.files.drop(node.ID)
	}
	file, err := root.OpenFile(node.Path, os.O_RDWR, 0)
	if errors.Is(err, fs.ErrPermission) {
		if !write {
			file, err = root.OpenFile(node.Path, os.O_RDONLY, 0)
			if err != nil {
				return nil, nil, err
			}
			return file, func() { file.Close() }, nil // not kept: a later write needs another
		}
		file, err = s.lifted(root, node)
	}
	if err != nil {
		return nil, nil, err
	}
	f := s.files.keep(node.ID, file)
	return f.file, func() { s.files.done(f) }, nil
}

// stillThere says whether a file kept open is the one just looked at, neither removed nor replaced.
func stillThere(file *os.File, now fs.FileInfo) bool {
	info, err := file.Stat()
	return err == nil && os.SameFile(info, now) && Links(info) > 0
}

// lifted opens a read-only file for writing. A program that made a file read-only keeps writing to it through the file it
// has open (git does); the protocol has no open file, so the owner's permission is given for the moment of opening.
func (s *Share) lifted(root *os.Root, node Node) (*os.File, error) {
	lock := s.files.lock(node.ID)
	lock.Lock()
	defer lock.Unlock()
	info, err := root.Lstat(node.Path)
	if err != nil {
		return nil, err
	}
	mode := info.Mode().Perm()
	if mode&0o200 == 0 {
		if err := root.Chmod(node.Path, mode|0o200); err != nil {
			return nil, err
		}
		defer root.Chmod(node.Path, mode)
	}
	return root.OpenFile(node.Path, os.O_RDWR, 0)
}

// dirtyFiles are the files written since they last reached the disk.
type dirtyFiles struct {
	mu  sync.Mutex
	ids map[uint64]bool
}

func newDirtyFiles() *dirtyFiles { return &dirtyFiles{ids: map[uint64]bool{}} }

func (d *dirtyFiles) add(id uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ids[id] = true
}

func (d *dirtyFiles) has(id uint64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ids[id]
}

func (d *dirtyFiles) remove(id uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.ids, id)
}

func (d *dirtyFiles) takeAll() map[uint64]bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	ids := d.ids
	d.ids = map[uint64]bool{}
	return ids
}

// Flush puts what was written on the disk. A call is answered when the system has the data; it reaches the disk within a
// second after.
func (s *Share) Flush() {
	root, err := s.current()
	if err != nil {
		return
	}
	for id := range s.dirty.takeAll() {
		f, ok := s.files.take(id)
		if ok {
			f.file.Sync()
			s.files.done(f)
			continue
		}
		at, ok := s.ids.pathOf(id)
		if !ok {
			continue
		}
		if file, err := root.Open(at); err == nil {
			file.Sync()
			file.Close()
		}
	}
}
