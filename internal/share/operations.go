package share

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The longest name a client may use.
const maxName = 255

// nameError says why a name cannot be one entry of a folder.
func nameError(name string) error {
	switch {
	case len(name) > maxName:
		return syscall.ENAMETOOLONG
	case name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00"):
		return syscall.EINVAL
	}
	return nil
}

// child describes the entry name of a folder.
func (s *Share) child(root *os.Root, folder Node, name string) (Node, error) {
	at := path.Join(folder.Path, name)
	info, err := root.Lstat(at)
	if err != nil {
		return Node{}, err
	}
	birth := birthTime(root, at, info)
	id := s.ids.number(folder.ID, name, info, birth)
	s.ids.learn(id, folder.ID, name)
	return Node{ID: id, Path: at, Info: info, birth: birth}, nil
}

// Parent is the folder that holds a node; the shared folder is its own parent, so nothing leads out.
func (s *Share) Parent(node Node) (Node, error) {
	root, err := s.current()
	if err != nil {
		return Node{}, err
	}
	at := path.Dir(node.Path)
	if at == "." {
		return s.stat(root, s.ids.rootID(), ".")
	}
	// The folders above are walked from the shared folder, which gives each the number it was found under.
	folder, err := s.stat(root, s.ids.rootID(), ".")
	if err != nil {
		return Node{}, err
	}
	for _, name := range strings.Split(at, "/") {
		if folder, err = s.child(root, folder, name); err != nil {
			return Node{}, err
		}
	}
	return folder, nil
}

// Lookup finds a name in a folder.
func (s *Share) Lookup(folder Node, name string) (Node, error) {
	root, err := s.current()
	if err != nil {
		return Node{}, err
	}
	if !folder.Info.IsDir() {
		return Node{}, syscall.ENOTDIR
	}
	switch name {
	case ".":
		return folder, nil
	case "..":
		return s.Parent(folder)
	}
	if err := nameError(name); err != nil {
		return Node{}, err
	}
	return s.child(root, folder, name)
}

// Changes are the attributes a client sets. A nil value or a zero time is left as it is.
type Changes struct {
	Mode         *uint32
	Size         *uint64
	Access       time.Time
	Modification time.Time
}

// SetAttributes changes a node's size, mode and times. The user, the group and the shared folder's own mode are not the
// client's to change.
func (s *Share) SetAttributes(node Node, changes Changes) error {
	root, err := s.current()
	if err != nil {
		return err
	}
	link := node.Info.Mode()&fs.ModeSymlink != 0
	if changes.Size != nil && !link {
		if node.Info.IsDir() {
			return syscall.EISDIR
		}
		file, done, err := s.use(root, node, true)
		if err != nil {
			return err
		}
		err = file.Truncate(int64(*changes.Size))
		done()
		if err != nil {
			return err
		}
		s.dirty.add(node.ID)
	}
	if changes.Mode != nil && !link && node.Path != "." && uint32(node.Info.Mode().Perm()) != *changes.Mode&0o777 {
		err := root.Chmod(node.Path, fs.FileMode(*changes.Mode&0o777))
		if err != nil && !errors.Is(err, syscall.ENOTSUP) { // a disk without modes keeps what it has
			return err
		}
	}
	if (!changes.Access.IsZero() || !changes.Modification.IsZero()) && !link {
		return root.Chtimes(node.Path, changes.Access, changes.Modification)
	}
	return nil
}

// How a file is created (RFC 1813).
const (
	Unchecked = iota // make it, or take the file that is there
	Guarded          // refuse when it is there
	Exclusive        // refuse when it is there, unless this call made it
)

// ErrHasContent says that an unchecked create that names no size found a file with content. The node is that file,
// taken as it is.
var ErrHasContent = errors.New("a create without a size found a file with content")

// Create makes a file, or takes the one that is there. An unchecked create of a file that is there sets its size when
// it names one, and changes nothing else; without a size the content stays, and ErrHasContent says that there is some.
// An exclusive create that made the file is recognised again by its verifier.
func (s *Share) Create(folder Node, name string, how int, changes Changes, verifier [8]byte) (Node, error) {
	root, err := s.current()
	if err != nil {
		return Node{}, err
	}
	if err := nameError(name); err != nil {
		return Node{}, err
	}
	at := path.Join(folder.Path, name)
	mode := fs.FileMode(0o644)
	if changes.Mode != nil {
		mode = fs.FileMode(*changes.Mode & 0o777)
	}
	file, err := root.OpenFile(at, os.O_RDWR|os.O_CREATE|os.O_EXCL, mode)
	switch {
	case err == nil:
		s.lists.forget(folder.Path)
		node, err := s.child(root, folder, name)
		if err != nil {
			file.Close()
			return Node{}, err
		}
		// Kept open: a file made read-only can still be written.
		s.files.done(s.files.keep(node.ID, file))
		if how == Exclusive {
			s.verifiers.put(node.ID, verifier)
			return node, nil
		}
		changes.Mode = nil
		if err := s.SetAttributes(node, changes); err != nil {
			return Node{}, err
		}
		return s.child(root, folder, name)
	case errors.Is(err, fs.ErrExist):
		node, lookErr := s.child(root, folder, name)
		if lookErr != nil {
			return Node{}, lookErr
		}
		switch {
		case how == Unchecked && node.Info.Mode().IsRegular():
			// A current Linux client saves over a file it has not looked at with this one call: size 0, no other.
			if changes.Size == nil {
				if node.Info.Size() > 0 {
					return node, ErrHasContent
				}
				return node, nil
			}
			// That client leaves the permission to this call. `SetAttributes` would lift a read-only mode, which is
			// only for a file a program still has open, so a file its owner made read-only is refused here.
			if node.Info.Mode().Perm()&0o200 == 0 {
				return Node{}, syscall.EACCES
			}
			if err := s.SetAttributes(node, Changes{Size: changes.Size}); err != nil {
				return Node{}, err
			}
			return s.child(root, folder, name)
		case how == Exclusive && s.verifiers.made(node.ID, verifier):
			return node, nil
		}
		return Node{}, syscall.EEXIST
	}
	return Node{}, err
}

// MakeFolder makes a folder.
func (s *Share) MakeFolder(folder Node, name string, changes Changes) (Node, error) {
	return s.make(folder, name, func(root *os.Root, at string) error {
		mode := fs.FileMode(0o755)
		if changes.Mode != nil {
			mode = fs.FileMode(*changes.Mode & 0o777)
		}
		return root.Mkdir(at, mode)
	})
}

// MakeLink makes a symbolic link. The client that reads it follows it on its own computer.
func (s *Share) MakeLink(folder Node, name, target string) (Node, error) {
	return s.make(folder, name, func(root *os.Root, at string) error { return root.Symlink(target, at) })
}

// MakeHardLink gives a file a second name.
func (s *Share) MakeHardLink(node, folder Node, name string) (Node, error) {
	made, err := s.make(folder, name, func(root *os.Root, at string) error { return root.Link(node.Path, at) })
	if err == nil && s.dirty.has(node.ID) {
		s.dirty.add(made.ID) // where numbers follow names, the file waits under its new name too
	}
	return made, err
}

// livesOn says whether a file has another name than the one about to go.
func livesOn(node Node) bool { return !node.Info.IsDir() && Links(node.Info) > 1 }

func (s *Share) make(folder Node, name string, create func(root *os.Root, at string) error) (Node, error) {
	root, err := s.current()
	if err != nil {
		return Node{}, err
	}
	if err := nameError(name); err != nil {
		return Node{}, err
	}
	if err := create(root, path.Join(folder.Path, name)); err != nil {
		return Node{}, err
	}
	s.lists.forget(folder.Path)
	return s.child(root, folder, name)
}

// Remove removes a file or an empty folder.
func (s *Share) Remove(folder Node, name string, isFolder bool) error {
	root, err := s.current()
	if err != nil {
		return err
	}
	if err := nameError(name); err != nil {
		return err
	}
	node, err := s.child(root, folder, name)
	if err != nil {
		return err
	}
	switch {
	case isFolder && !node.Info.IsDir():
		return syscall.ENOTDIR
	case !isFolder && node.Info.IsDir():
		return syscall.EISDIR
	}
	// A file without a name is closed first, so that its space is free and nothing more is written to it. One with another
	// name stays open and still waits to reach the disk: git names every object this way.
	linked := livesOn(node)
	if !linked {
		s.files.drop(node.ID)
	}
	if err := root.Remove(node.Path); err != nil {
		return err
	}
	if !linked {
		s.dirty.remove(node.ID)
	}
	s.ids.forget(node.ID, folder.ID, name, linked)
	s.lists.forget(folder.Path)
	s.lists.forget(node.Path)
	return nil
}

// Rename moves a file or folder, over what is there.
func (s *Share) Rename(from Node, fromName string, to Node, toName string) error {
	root, err := s.current()
	if err != nil {
		return err
	}
	if err := errors.Join(nameError(fromName), nameError(toName)); err != nil {
		return err
	}
	node, err := s.child(root, from, fromName)
	if err != nil {
		return err
	}
	over, overErr := s.child(root, to, toName)
	if err := root.Rename(node.Path, path.Join(to.Path, toName)); err != nil {
		return err
	}
	if overErr == nil && over.ID != node.ID {
		linked := livesOn(over)
		if !linked {
			s.files.drop(over.ID)
			s.dirty.remove(over.ID)
		}
		s.ids.forget(over.ID, to.ID, toName, linked)
	}
	s.ids.move(node.ID, node.birth, from.ID, fromName, to.ID, toName)
	s.lists.forget(from.Path)
	s.lists.forget(to.Path)
	if node.Info.IsDir() {
		s.lists.clear()
	}
	return nil
}

// ReadLink is where a symbolic link points, as it was written.
func (s *Share) ReadLink(node Node) (string, error) {
	root, err := s.current()
	if err != nil {
		return "", err
	}
	return root.Readlink(node.Path)
}

// ReadAt reads from a file; fewer bytes than asked mean its end.
func (s *Share) ReadAt(node Node, buffer []byte, offset int64) (int, error) {
	root, err := s.current()
	if err != nil {
		return 0, err
	}
	file, done, err := s.use(root, node, false)
	if err != nil {
		return 0, err
	}
	defer done()
	n, err := file.ReadAt(buffer, offset)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return n, err
}

// WriteAt writes into a file. It reaches the disk within a second.
func (s *Share) WriteAt(node Node, data []byte, offset int64) error {
	root, err := s.current()
	if err != nil {
		return err
	}
	file, done, err := s.use(root, node, true)
	if err != nil {
		return err
	}
	defer done()
	if _, err := file.WriteAt(data, offset); err != nil {
		return err
	}
	s.dirty.add(node.ID)
	return nil
}

// Commit notes that what was written to a file is to reach the disk.
func (s *Share) Commit(node Node) error {
	if _, err := s.current(); err != nil {
		return err
	}
	s.dirty.add(node.ID)
	return nil
}

// verifiers remember which exclusive create made a file, so that the same create sent again succeeds.
type verifiers struct {
	mu   sync.Mutex
	byID map[uint64][8]byte
}

func newVerifiers() *verifiers { return &verifiers{byID: map[uint64][8]byte{}} }

func (v *verifiers) put(id uint64, verifier [8]byte) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.byID) >= 4096 {
		clear(v.byID)
	}
	v.byID[id] = verifier
}

func (v *verifiers) made(id uint64, verifier [8]byte) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	made, ok := v.byID[id]
	return ok && made == verifier
}

// Capacity is the room on the disk, in bytes and in files.
type Capacity struct {
	Total, Free      uint64
	Files, FreeFiles uint64
}

func (s *Share) Capacity() (Capacity, error) {
	if _, err := s.current(); err != nil {
		return Capacity{}, err
	}
	var disk syscall.Statfs_t
	if err := syscall.Statfs(s.folder, &disk); err != nil {
		return Capacity{}, err
	}
	free, total, err := s.system.Space(s.folder)
	if err != nil {
		return Capacity{}, err
	}
	return Capacity{Total: total, Free: free, Files: uint64(disk.Files), FreeFiles: uint64(disk.Ffree)}, nil
}
