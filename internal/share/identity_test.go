package share

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/AutoByteus/autobyteus-file-server/internal/nfstest"
)

// An exFAT disk keeps birth times to 10 ms, so files made one after the other have the same one.
func sameInstant(t *testing.T) {
	real := birthTime
	birthTime = func(*os.Root, string, fs.FileInfo) uint32 { return 7 }
	t.Cleanup(func() { birthTime = real })
}

func exfatShare(t *testing.T) (*Share, Node) {
	t.Helper()
	share, err := New(nfstest.NewDisk("volume", "exfat").System(), Options{Folder: t.TempDir(), Volume: "volume", Secret: []byte("0123456789abcdef")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(share.Close)
	if state := share.Look().State; state != OK {
		t.Fatalf("state %s", state)
	}
	root, err := share.Root()
	if err != nil {
		t.Fatal(err)
	}
	return share, root
}

func create(t *testing.T, share *Share, folder Node, name string) Node {
	t.Helper()
	node, err := share.Create(folder, name, Guarded, Changes{}, [8]byte{})
	if err != nil {
		t.Fatal(err)
	}
	return node
}

func lookup(t *testing.T, share *Share, folder Node, name string) Node {
	t.Helper()
	node, err := share.Lookup(folder, name)
	if err != nil {
		t.Fatal(err)
	}
	return node
}

func TestARenamedFileKeepsANumberThatNoOtherFileGets(t *testing.T) {
	sameInstant(t)
	share, root := exfatShare(t)
	// git writes its configuration like this, several times in a row.
	given := map[uint64]bool{}
	for turn := range 3 {
		lock := create(t, share, root, "config.lock")
		if given[lock.ID] {
			t.Fatalf("turn %d: the new file has the number of another", turn)
		}
		given[lock.ID] = true
		if err := share.WriteAt(lock, []byte{byte('a' + turn)}, 0); err != nil {
			t.Fatal(err)
		}
		if err := share.Rename(root, "config.lock", root, "config"); err != nil {
			t.Fatal(err)
		}
		if now := lookup(t, share, root, "config"); now.ID != lock.ID {
			t.Fatalf("turn %d: the renamed file changed its number", turn)
		}
	}
	config := lookup(t, share, root, "config")
	lock := create(t, share, root, "config.lock")
	if lock.ID == config.ID {
		t.Fatal("two files have one number")
	}
	if again := lookup(t, share, root, "config.lock"); again.ID != lock.ID {
		t.Fatal("the new file changed its number")
	}
	found, err := share.Find(share.Handle(config))
	if err != nil || found.Path != "config" {
		t.Fatalf("the handle of the renamed file: %q, %v", found.Path, err)
	}
	content := make([]byte, 8)
	n, err := share.ReadAt(found, content, 0)
	if err != nil || string(content[:n]) != "c" {
		t.Fatalf("read %q, %v", content[:n], err)
	}
}

func TestTheNumberOfARemovedFileIsNotGivenAgain(t *testing.T) {
	sameInstant(t)
	share, root := exfatShare(t)
	first := create(t, share, root, "note")
	handle := share.Handle(first)
	if err := share.Remove(root, "note", false); err != nil {
		t.Fatal(err)
	}
	second := create(t, share, root, "note")
	if second.ID == first.ID {
		t.Fatal("the new file has the number of the removed one")
	}
	if _, err := share.Find(handle); !errors.Is(err, ErrStale) {
		t.Fatalf("the handle of the removed file: %v", err)
	}
	if found, err := share.Find(share.Handle(second)); err != nil || found.ID != second.ID {
		t.Fatalf("the handle of the new file: %v", err)
	}
}

// Someone on the storage computer puts a copy in a file's place; a copy can keep the birth time, and with it the number.
func TestAFileReplacedOnTheStorageComputerIsTheOneReadAndWritten(t *testing.T) {
	sameInstant(t)
	share, root := exfatShare(t)
	note := create(t, share, root, "note")
	if err := share.WriteAt(note, []byte("old"), 0); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(share.folder, "note")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := lookup(t, share, root, "note")
	content := make([]byte, 8)
	n, err := share.ReadAt(now, content, 0)
	if err != nil || string(content[:n]) != "new" {
		t.Fatalf("read %q, %v", content[:n], err)
	}
	if err := share.WriteAt(now, []byte("NEW"), 0); err != nil {
		t.Fatal(err)
	}
	if on, err := os.ReadFile(path); err != nil || string(on) != "NEW" {
		t.Fatalf("on the disk %q, %v", on, err)
	}
}
