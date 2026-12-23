package share

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
)

// ErrStale says that a handle names no file (any more).
var ErrStale = errors.New("no file has this handle")

// Node is one file or folder of the share.
type Node struct {
	ID    uint64
	Path  string // relative to the shared folder; "." is the folder itself
	Info  fs.FileInfo
	birth uint32
}

// Key tells this file at this name from every other, also from one made again under the name, to which a disk may
// give the same number.
func (n Node) Key() string { return fmt.Sprintf("%d %d %s", n.ID, n.birth, n.Path) }

// birthTime reads when a file was made. A test stands in for a disk that records it coarsely.
var birthTime = birthOf

// The number of the folder itself on a disk without lasting numbers.
const rootNumber = 1<<63 | 1

// File systems whose file numbers stay with a file for as long as it exists.
var lastingNumbers = map[string]bool{"apfs": true, "hfs": true, "ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true, "zfs": true, "f2fs": true}

type spot struct {
	parent uint64
	name   string
}

// kept is a number that stays with the file at a spot although the spot alone would give another: after a rename.
type kept struct {
	id    uint64
	birth uint32
}

// identities gives each file a number. On a disk whose numbers last it is the disk's. Elsewhere (exFAT, FAT, and any
// file system not known to keep them) it is our own: it follows from the folder, the name and the birth time, so that
// it is the same after this program has started again. A renamed file keeps its number. No number is given to a second
// file, also when both were made within the instant that the disk can tell apart. It also remembers where each number
// was last seen, which is where a handle is looked for first.
type identities struct {
	mu      sync.Mutex
	lasting bool
	device  uint64
	root    uint64
	moved   map[spot]kept
	spots   map[uint64]spot
	other   map[uint64]spot // where a number was seen before the latest look: a file with several names has another
	gone    map[uint64]bool // our numbers whose file was removed or written over
}

func newIdentities() *identities {
	return &identities{moved: map[spot]kept{}, spots: map[uint64]spot{}, other: map[uint64]spot{}, gone: map[uint64]bool{}}
}

// use prepares for the folder that was opened. What is remembered stays good when the same disk comes back.
func (s *identities) use(fileSystem string, root fs.FileInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lasting = lastingNumbers[fileSystem]
	s.device = deviceOf(root)
	s.root = rootNumber
	if s.lasting {
		s.root = inodeOf(root)
	}
}

func (s *identities) rootID() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.root
}

func (s *identities) keepsNumbers() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lasting
}

// number of the entry name in the folder parent. A file of another disk mounted inside the share gets a number of our
// own, so that it cannot be taken for a file of this disk. Ours have the top bit, which the disk's never have.
func (s *identities) number(parent uint64, name string, info fs.FileInfo, birth uint32) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lasting && deviceOf(info) == s.device {
		return inodeOf(info)
	}
	at := spot{parent, name}
	if k, ok := s.moved[at]; ok && k.birth == birth {
		return k.id
	}
	from := binary.BigEndian.AppendUint64(nil, parent)
	from = binary.BigEndian.AppendUint32(from, birth)
	from = append(from, name...)
	// The first of the numbers for this name that is free: not that of a removed file, nor of one now elsewhere.
	for again := 0; ; again++ {
		id := hash(string(from)) | 1<<63
		if held, ok := s.spots[id]; !s.gone[id] && (!ok || held == at) {
			return id
		}
		from = append(from, 0)
	}
}

func (s *identities) removed(id uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gone[id]
}

func (s *identities) learn(id, parent uint64, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := spot{parent, name}
	if was, ok := s.spots[id]; ok && was != at {
		s.other[id] = was
	}
	s.spots[id] = at
}

// adopt gives the file found at a spot the number an earlier handle carries for it, from before this program started.
func (s *identities) adopt(id uint64, birth uint32, parent uint64, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.lasting {
		s.moved[spot{parent, name}] = kept{id, birth}
	}
	s.spots[id] = spot{parent, name}
}

// forget drops what is known about a name that was removed or written over. A file that lives on under another name is
// found there again.
func (s *identities) forget(id, parent uint64, name string, livesOn bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := spot{parent, name}
	delete(s.moved, at)
	other, known := s.other[id]
	if known && other == at {
		delete(s.other, id)
		known = false
	}
	if s.spots[id] == at {
		delete(s.spots, id)
		if livesOn && known {
			s.spots[id] = other
		}
		delete(s.other, id)
	}
	if id&(1<<63) != 0 { // the disk's own numbers are the disk's to give again
		s.gone[id] = true
	}
}

// move keeps the number of a file that was renamed.
func (s *identities) move(id uint64, birth uint32, fromParent uint64, fromName string, toParent uint64, toName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.moved, spot{fromParent, fromName})
	if !s.lasting {
		s.moved[spot{toParent, toName}] = kept{id, birth}
	}
	s.spots[id] = spot{toParent, toName}
}

// chain lists the spots from the folder down to a number.
func (s *identities) chain(id uint64) ([]spot, []uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var spots []spot
	var ids []uint64
	for id != s.root {
		at, ok := s.spots[id]
		if !ok || len(spots) > 4096 {
			return nil, nil, false
		}
		spots = append([]spot{at}, spots...)
		ids = append([]uint64{id}, ids...)
		id = at.parent
	}
	return spots, ids, true
}

// pathOf is where a number was last seen.
func (s *identities) pathOf(id uint64) (string, bool) {
	spots, _, ok := s.chain(id)
	if !ok {
		return "", false
	}
	if len(spots) == 0 {
		return ".", true
	}
	names := make([]string, len(spots))
	for i, at := range spots {
		names[i] = at.name
	}
	return strings.Join(names, "/"), true
}

// A handle is at most 64 bytes (RFC 1813): a signature (8), the file's number (8), a hash of its birth time (4), its
// depth (1), a hash of its path (8), and one byte per folder from the share down to it, to find it again after this
// program has started again.
const (
	signatureSize = 8
	fixedSize     = signatureSize + 8 + 4 + 1 + 8
	maxDepth      = 64 - fixedSize
)

func oneByte(v uint64) byte {
	h := fnv.New32a()
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], v)
	h.Write(b[:])
	sum := h.Sum32()
	return byte(sum ^ sum>>8 ^ sum>>16 ^ sum>>24)
}

func hash(text string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(text))
	return h.Sum64()
}

func (s *Share) sign(body []byte) []byte {
	m := hmac.New(sha256.New, s.secret)
	m.Write(body)
	return m.Sum(nil)[:signatureSize]
}

// Handle names a node for the client, also after this program has started again.
func (s *Share) Handle(node Node) []byte {
	spots, ids, _ := s.ids.chain(node.ID)
	lasting := s.ids.keepsNumbers()
	depth := min(len(spots), 255)
	body := binary.BigEndian.AppendUint64(nil, node.ID)
	body = binary.BigEndian.AppendUint32(body, node.birth)
	body = append(body, byte(depth))
	body = binary.BigEndian.AppendUint64(body, hash(node.Path))
	for i := range min(depth, maxDepth) {
		if lasting {
			body = append(body, oneByte(ids[i]))
		} else {
			body = append(body, oneByte(hash(spots[i].name)))
		}
	}
	return append(s.sign(body), body...)
}

// Root is the shared folder itself.
func (s *Share) Root() (Node, error) {
	root, err := s.current()
	if err != nil {
		return Node{}, err
	}
	return s.stat(root, s.ids.rootID(), ".")
}

func (s *Share) stat(root *os.Root, id uint64, at string) (Node, error) {
	info, err := root.Lstat(at)
	if err != nil {
		return Node{}, err
	}
	return Node{ID: id, Path: at, Info: info, birth: birthTime(root, at, info)}, nil
}

// Refresh reads the node's attributes again.
func (s *Share) Refresh(node Node) (Node, error) {
	root, err := s.current()
	if err != nil {
		return Node{}, err
	}
	return s.stat(root, node.ID, node.Path)
}

type wanted struct {
	id      uint64
	birth   uint32
	depth   int
	path    uint64
	chain   []byte
	lasting bool
}

// Find turns a handle into the file it names, where that file is now.
func (s *Share) Find(handle []byte) (Node, error) {
	if len(handle) < fixedSize || !hmac.Equal(s.sign(handle[signatureSize:]), handle[:signatureSize]) {
		return Node{}, ErrStale
	}
	root, err := s.current()
	if err != nil {
		return Node{}, err
	}
	body := handle[signatureSize:]
	want := wanted{
		id: binary.BigEndian.Uint64(body), birth: binary.BigEndian.Uint32(body[8:]), depth: int(body[12]),
		path: binary.BigEndian.Uint64(body[13:]), chain: body[21:], lasting: s.ids.keepsNumbers(),
	}
	if s.ids.removed(want.id) {
		return Node{}, ErrStale
	}
	if at, ok := s.ids.pathOf(want.id); ok {
		node, err := s.stat(root, want.id, at)
		if err == nil && node.birth == want.birth && (!want.lasting || deviceOf(node.Info) != s.ids.device || inodeOf(node.Info) == want.id) {
			return node, nil
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Node{}, err
		}
	}
	// Walk down from the folder, only into entries whose byte matches.
	if want.depth > 0 && want.depth <= maxDepth && len(want.chain) == want.depth {
		if node, ok := s.walk(root, s.ids.rootID(), ".", want, 0); ok {
			return node, nil
		}
	}
	return Node{}, ErrStale
}

func (s *Share) walk(root *os.Root, parent uint64, directory string, want wanted, level int) (Node, bool) {
	names, err := namesIn(root, directory)
	if err != nil {
		return Node{}, false
	}
	for _, name := range names {
		if !want.lasting && oneByte(hash(name)) != want.chain[level] {
			continue
		}
		at := path.Join(directory, name)
		info, err := root.Lstat(at)
		if err != nil {
			continue
		}
		birth := birthTime(root, at, info)
		id := s.ids.number(parent, name, info, birth)
		if want.lasting && oneByte(id) != want.chain[level] {
			continue
		}
		if level == want.depth-1 {
			if birth != want.birth || want.lasting && id != want.id || !want.lasting && hash(at) != want.path {
				continue
			}
			s.ids.adopt(want.id, birth, parent, name)
			return Node{ID: want.id, Path: at, Info: info, birth: birth}, true
		}
		if !info.IsDir() {
			continue
		}
		s.ids.learn(id, parent, name)
		if node, ok := s.walk(root, id, at, want, level+1); ok {
			return node, true
		}
	}
	return Node{}, false
}
