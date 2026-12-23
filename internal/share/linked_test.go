package share

import (
	"testing"

	"github.com/AutoByteus/autobyteus-file-server/internal/nfstest"
)

// The files the share writes to the disk at its next flush are those that wait, each through the file it keeps open or
// at the place it knows. These tests look at both, with the open file put aside as a busy share would put it.
func apfsShare(t *testing.T) (*Share, Node) {
	t.Helper()
	share, err := New(nfstest.NewDisk("volume", "apfs").System(), Options{Folder: t.TempDir(), Volume: "volume", Secret: []byte("0123456789abcdef")})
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

func written(t *testing.T, share *Share, folder Node, name string) Node {
	t.Helper()
	node := create(t, share, folder, name)
	if err := share.WriteAt(node, []byte("object"), 0); err != nil {
		t.Fatal(err)
	}
	return node
}

func waitsAt(t *testing.T, share *Share, id uint64, name string) {
	t.Helper()
	share.files.drop(id)
	if !share.dirty.has(id) {
		t.Fatalf("the file lives on as %q but nothing waits to reach the disk", name)
	}
	if at, ok := share.ids.pathOf(id); !ok || at != name {
		t.Fatalf("the flush looks for the file at %q (%v), not at %q", at, ok, name)
	}
}

// What git does for every object: write a temporary file, link it to its name, remove the temporary one.
func TestAFileThatLosesOneOfItsNamesStillReachesTheDisk(t *testing.T) {
	for _, disk := range []struct {
		kind  string
		share func(*testing.T) (*Share, Node)
	}{{"numbers that last", apfsShare}, {"numbers that follow names", exfatShare}} {
		t.Run(disk.kind, func(t *testing.T) {
			share, root := disk.share(t)
			temporary := written(t, share, root, "tmp_obj_x")
			final, err := share.MakeHardLink(temporary, root, "final")
			if err != nil {
				t.Fatal(err)
			}
			if err := share.Remove(root, "tmp_obj_x", false); err != nil {
				t.Fatal(err)
			}
			waitsAt(t, share, final.ID, "final")
		})
	}
}

func TestAFileRenamedOverThatHasAnotherNameStillReachesTheDisk(t *testing.T) {
	share, root := apfsShare(t)
	object := written(t, share, root, "first")
	if _, err := share.MakeHardLink(object, root, "second"); err != nil {
		t.Fatal(err)
	}
	written(t, share, root, "next")
	if err := share.Rename(root, "next", root, "first"); err != nil {
		t.Fatal(err)
	}
	waitsAt(t, share, object.ID, "second")
}

func TestARemovedFileWaitsForNothing(t *testing.T) {
	share, root := apfsShare(t)
	only := written(t, share, root, "only")
	if err := share.Remove(root, "only", false); err != nil {
		t.Fatal(err)
	}
	if share.dirty.has(only.ID) {
		t.Fatal("a file that is gone still waits")
	}
	if at, ok := share.ids.pathOf(only.ID); ok {
		t.Fatalf("still found at %q", at)
	}
}
