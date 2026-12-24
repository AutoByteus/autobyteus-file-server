package share

import (
	"os"
	"slices"
	"sync"
	"time"
)

// Entry is one name of a folder. Its cookie says where a listing goes on after it.
type Entry struct {
	Cookie uint64
	Name   string
}

// The first two entries of every listing.
const (
	SelfCookie   = 1
	ParentCookie = 2
)

type listing struct {
	modified time.Time
	entries  []Entry
}

// listCache keeps the folders being listed, so that a long listing does not read its folder again for every part.
type listCache struct {
	mu     sync.Mutex
	byPath map[string]listing
}

func newListCache() *listCache { return &listCache{byPath: map[string]listing{}} }

func (c *listCache) get(path string, modified time.Time) ([]Entry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	l, ok := c.byPath[path]
	if !ok || !l.modified.Equal(modified) {
		return nil, false
	}
	return l.entries, true
}

func (c *listCache) put(path string, l listing) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.byPath) >= 256 {
		clear(c.byPath)
	}
	c.byPath[path] = l
}

func (c *listCache) forget(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.byPath, path)
}

func (c *listCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.byPath)
}

func namesIn(root *os.Root, path string) ([]string, error) {
	dir, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.Readdirnames(-1)
}

// List gives the entries of a folder after a cookie, "." and ".." included. They are ordered by a hash of each name, so a
// cookie stays right while entries come and go: a folder can be emptied while it is listed.
func (s *Share) List(folder Node, after uint64) ([]Entry, error) {
	root, err := s.current()
	if err != nil {
		return nil, err
	}
	info, err := root.Lstat(folder.Path)
	if err != nil {
		return nil, err
	}
	entries, ok := s.lists.get(folder.Path, info.ModTime())
	if !ok || after == 0 {
		names, err := namesIn(root, folder.Path)
		if err != nil {
			return nil, err
		}
		entries = make([]Entry, len(names))
		for i, name := range names {
			entries[i] = Entry{Cookie: hash(name)>>1 | 4, Name: name}
		}
		slices.SortFunc(entries, func(a, b Entry) int {
			if a.Cookie < b.Cookie || a.Cookie == b.Cookie && a.Name < b.Name {
				return -1
			}
			return 1
		})
		for i := 1; i < len(entries); i++ {
			if entries[i].Cookie <= entries[i-1].Cookie {
				entries[i].Cookie = entries[i-1].Cookie + 1
			}
		}
		s.lists.put(folder.Path, listing{info.ModTime(), entries})
	}
	all := append([]Entry{{SelfCookie, "."}, {ParentCookie, ".."}}, entries...)
	from, _ := slices.BinarySearchFunc(all, after, func(e Entry, cookie uint64) int {
		if e.Cookie <= cookie {
			return -1
		}
		return 1
	})
	return all[from:], nil
}
