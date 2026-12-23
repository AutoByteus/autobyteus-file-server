package nfs_test

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/AutoByteus/autobyteus-file-server/internal/nfs"
	"github.com/AutoByteus/autobyteus-file-server/internal/nfstest"
	"github.com/AutoByteus/autobyteus-file-server/internal/share"
	"github.com/AutoByteus/autobyteus-file-server/internal/xdr"
)

const (
	account = 501
	token   = "0123456789abcdef0123456789abcdef"
	secret  = "a secret that signs the handles of this share"
)

type fixture struct {
	t      *testing.T
	folder string
	disk   *nfstest.Disk
	share  *share.Share
	server *nfs.Server
}

func newFixture(t *testing.T, kind string) *fixture {
	t.Helper()
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, folder: folder, disk: nfstest.NewDisk("volume-one", kind)}
	f.start(false)
	return f
}

// start runs the program again for the same folder, as after a restart.
func (f *fixture) start(mayMake bool) share.Status {
	f.t.Helper()
	served, err := share.New(f.disk.System(), share.Options{Folder: f.folder, Volume: "volume-one", Secret: []byte(secret), Make: mayMake})
	if err != nil {
		f.t.Fatal(err)
	}
	f.share, f.server = served, nfs.NewServer(served)
	f.t.Cleanup(served.Close)
	return served.Look()
}

// connect opens a stream to the program, as the node's carrier does for a Linux computer.
func (f *fixture) connect(uid uint32) *nfstest.Client {
	f.t.Helper()
	return f.open("linux", token, uid)
}

// open starts a stream for a computer of this system, whose mount has this token.
func (f *fixture) open(system, token string, uid uint32) *nfstest.Client {
	f.t.Helper()
	near, far := net.Pipe()
	go f.server.Serve(far)
	opening := `{"uid":` + strconv.Itoa(account) + `,"gid":20,"token":"` + token + `","system":"` + system + `"}`
	if _, err := near.Write([]byte(opening + "\n")); err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { near.Close() })
	return nfstest.New(near, uid)
}

// mounted gives a client and the handle of the shared folder.
func (f *fixture) mounted() (*nfstest.Client, nfstest.Handle) {
	f.t.Helper()
	c := f.connect(account)
	status, root, err := c.Mount("/" + token)
	f.ok(status, err)
	return c, root
}

func (f *fixture) ok(status uint32, err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
	if status != 0 {
		f.t.Fatalf("status %d", status)
	}
}

func (f *fixture) want(want, status uint32, err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
	if status != want {
		f.t.Fatalf("status %d, want %d", status, want)
	}
}

func (f *fixture) path(name string) string { return filepath.Join(f.folder, name) }

func (f *fixture) write(name, content string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.path(name)), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.path(name), []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) content(name string) string {
	f.t.Helper()
	data, err := os.ReadFile(f.path(name))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f *fixture) create(c *nfstest.Client, folder nfstest.Handle, name string) nfstest.Handle {
	f.t.Helper()
	status, h, err := c.Create(folder, name, nfstest.Guarded, 0o644, 0)
	f.ok(status, err)
	return h
}

func (f *fixture) lookup(c *nfstest.Client, folder nfstest.Handle, names ...string) nfstest.Handle {
	f.t.Helper()
	for _, name := range names {
		status, h, _, err := c.Lookup(folder, name)
		f.ok(status, err)
		folder = h
	}
	return folder
}

func TestFilesAreMadeWrittenAndReadBack(t *testing.T) {
	f := newFixture(t, "apfs")
	c, root := f.mounted()

	status, attributes, err := c.GetAttributes(root)
	f.ok(status, err)
	if attributes.Type != 2 || attributes.Mode != 0o700 {
		t.Fatalf("the shared folder is private to its user: %+v", attributes)
	}
	file := f.create(c, root, "a.txt")
	status, err = c.Write(file, 0, []byte("hello, "), 0)
	f.ok(status, err)
	status, err = c.Write(file, 7, []byte("world"), 2)
	f.ok(status, err)
	status, err = c.Commit(file)
	f.ok(status, err)
	status, data, end, err := c.Read(file, 0, 100)
	f.ok(status, err)
	if string(data) != "hello, world" || !end || f.content("a.txt") != "hello, world" {
		t.Fatalf("read %q end %v", data, end)
	}
	status, data, end, err = c.Read(file, 7, 3)
	f.ok(status, err)
	if string(data) != "wor" || end {
		t.Fatalf("read %q end %v", data, end)
	}
	status, attributes, err = c.GetAttributes(file)
	f.ok(status, err)
	if attributes.UID != account || attributes.GID != 20 || attributes.Size != 12 || attributes.Mode != 0o644 {
		t.Fatalf("a file appears as the account that uses the folder: %+v", attributes)
	}
	size := uint64(5)
	status, err = c.SetAttributes(file, nil, &size)
	f.ok(status, err)
	mode := uint32(0o755)
	status, err = c.SetAttributes(file, &mode, nil)
	f.ok(status, err)
	if info, err := os.Stat(f.path("a.txt")); err != nil || info.Size() != 5 || info.Mode().Perm() != 0o755 {
		t.Fatalf("size and mode: %v %v", info, err)
	}
}

func TestOnlyTheTokenOfTheStreamMounts(t *testing.T) {
	f := newFixture(t, "apfs")
	c := f.connect(account)
	status, _, err := c.Mount("/" + "ffffffffffffffffffffffffffffffff")
	f.want(13, status, err)
}

func TestOnlyTheOpeningsAccountAndRootMayCall(t *testing.T) {
	f := newFixture(t, "apfs")
	_, root := f.mounted()
	status, _, err := f.connect(account + 1).GetAttributes(root)
	f.want(13, status, err)
	status, _, err = f.connect(account+1).Create(root, "x", nfstest.Guarded, 0o644, 0)
	f.want(13, status, err)
	status, _, err = f.connect(0).GetAttributes(root)
	f.ok(status, err)
}

// The second computer still thinks there is no file and creates it: it names no size. It is told once to look again,
// in the way its system understands, so that a save empties what is there; the content stays in any case.
func TestACreateWithoutASizeKeepsWhatIsInTheFile(t *testing.T) {
	for system, lookAgain := range map[string]uint32{"linux": 70, "darwin": 17} {
		t.Run(system, func(t *testing.T) {
			f := newFixture(t, "apfs")
			f.write("log", "first computer\n")
			c := f.open(system, token, account)
			status, root, err := c.Mount("/" + token)
			f.ok(status, err)

			status, _, err = c.CreateAsking(root, "log", 0o644, nil)
			f.want(lookAgain, status, err)
			status, looked, _, err := c.Lookup(root, "log")
			f.ok(status, err)
			// A current Linux client sends the create again without looking: it gets the file.
			status, file, err := c.CreateAsking(root, "log", 0o644, nil)
			f.ok(status, err)
			if string(file) != string(looked) || f.content("log") != "first computer\n" {
				t.Fatalf("another file, or changed: %q", f.content("log"))
			}
			status, attributes, err := c.GetAttributes(file)
			f.ok(status, err)
			if attributes.Size != 15 {
				t.Fatalf("size %d", attributes.Size)
			}
			status, _, err = c.Create(root, "log", nfstest.Guarded, 0o644, 0)
			f.want(17, status, err)
			status, _, err = c.Create(root, "log", nfstest.Exclusive, 0o644, 7)
			f.want(17, status, err)
		})
	}
}

// Nothing of another computer's can be left in an empty or a new file.
func TestACreateWithoutASizeOfANewOrEmptyFileGetsItAtOnce(t *testing.T) {
	f := newFixture(t, "apfs")
	f.write("empty", "")
	c, root := f.mounted()

	for _, name := range []string{"new", "new", "empty"} {
		status, _, err := c.CreateAsking(root, name, 0o644, nil)
		f.ok(status, err)
	}
}

func TestTheMarkToLookAgainIsOfOneMountAndOneFile(t *testing.T) {
	// A disk with lasting file numbers, and one without, where the program gives its own.
	for _, kind := range []string{"apfs", "exfat"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t, kind)
			f.write("log", "text")
			f.write("other", "text")
			c, root := f.mounted()
			status, sub, err := c.MakeFolder(root, "sub")
			f.ok(status, err)
			f.write("sub/log", "text")

			told := func(c *nfstest.Client, folder nfstest.Handle, name string) {
				t.Helper()
				status, _, err := c.CreateAsking(folder, name, 0o644, nil)
				f.want(70, status, err)
				status, _, err = c.CreateAsking(folder, name, 0o644, nil)
				f.ok(status, err)
			}
			told(c, root, "log")
			told(c, root, "other")
			told(c, sub, "log")

			const second = "fedcba9876543210fedcba9876543210"
			another := f.open("linux", second, account)
			status, itsRoot, err := another.Mount("/" + second)
			f.ok(status, err)
			told(another, itsRoot, "log")

			// Deleted and made again under its name: a new file, which this computer does not know either.
			if err := os.Remove(f.path("log")); err != nil {
				t.Fatal(err)
			}
			time.Sleep(20 * time.Millisecond) // more than a step of the disk's clock, so that it has another birth time
			f.write("log", "made again")
			told(c, root, "log")
		})
	}
}

func TestTheMarkToLookAgainIsForgotten(t *testing.T) {
	f := newFixture(t, "apfs")
	f.server.ForgetMarksAfter(50 * time.Millisecond)
	f.write("log", "text")
	c, root := f.mounted()

	for range 2 {
		status, _, err := c.CreateAsking(root, "log", 0o644, nil)
		f.want(70, status, err)
		time.Sleep(500 * time.Millisecond)
	}
}

func TestAnOpeningNamesItsSystem(t *testing.T) {
	f := newFixture(t, "apfs")
	for _, system := range []string{"", "windows", "Linux"} {
		if _, _, err := f.open(system, token, account).Mount("/" + token); err == nil {
			t.Fatalf("served a computer of system %q", system)
		}
	}
}

// A current Linux client saves over a file it has not looked at with one CREATE of size 0 and nothing after it.
func TestACreateThatNamesASizeSetsItAndNothingElse(t *testing.T) {
	f := newFixture(t, "apfs")
	f.write("saved", "a long first text\n")
	if err := os.Chmod(filepath.Join(f.folder, "saved"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, root := f.mounted()

	empty := uint64(0)
	status, file, err := c.CreateAsking(root, "saved", 0o755, &empty)
	f.ok(status, err)
	if f.content("saved") != "" {
		t.Fatalf("not emptied: %q", f.content("saved"))
	}
	status, err = c.Write(file, 0, []byte("short\n"), 0)
	f.ok(status, err)
	if f.content("saved") != "short\n" {
		t.Fatalf("after the write: %q", f.content("saved"))
	}
	info, err := os.Stat(filepath.Join(f.folder, "saved"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the mode is not the create's to change: %v %v", info.Mode(), err)
	}
}

// A current Linux client leaves the permission of such a save to the create.
func TestACreateThatNamesASizeIsRefusedForAReadOnlyFile(t *testing.T) {
	f := newFixture(t, "apfs")
	f.write("protected", "the text its owner protected\n")
	if err := os.Chmod(f.path("protected"), 0o444); err != nil {
		t.Fatal(err)
	}
	c, root := f.mounted()

	empty := uint64(0)
	status, _, err := c.CreateAsking(root, "protected", 0o644, &empty)
	f.want(13, status, err)
	info, err := os.Stat(f.path("protected"))
	if err != nil || info.Mode().Perm() != 0o444 || f.content("protected") != "the text its owner protected\n" {
		t.Fatalf("mode %v content %q %v", info.Mode(), f.content("protected"), err)
	}
	// Without a size it may be an opening to read or to add: the client is told to look again, and checks then itself.
	status, _, err = c.CreateAsking(root, "protected", 0o644, nil)
	f.want(70, status, err)
	status, _, err = c.CreateAsking(root, "protected", 0o644, nil)
	f.ok(status, err)
}

func TestAnExclusiveCreateIsReallyExclusive(t *testing.T) {
	f := newFixture(t, "apfs")
	c, root := f.mounted()
	other := f.connect(account)

	status, first, err := c.Create(root, "lock", nfstest.Exclusive, 0, 11)
	f.ok(status, err)
	status, _, err = other.Create(root, "lock", nfstest.Exclusive, 0, 12)
	f.want(17, status, err)
	// The same create again, as a client sends it when an answer was lost, is the same file.
	status, again, err := c.Create(root, "lock", nfstest.Exclusive, 0, 11)
	f.ok(status, err)
	if string(first) != string(again) {
		t.Fatal("another handle for the same create")
	}
}

func TestACallSentAgainOverANewStreamGetsItsFirstAnswer(t *testing.T) {
	f := newFixture(t, "apfs")
	f.write("a", "a")
	f.write("b", "b")
	c, root := f.mounted()

	remove := c.Record(5000, xdr.ProgramNFS, 12, func(w *xdr.Writer) { w.Opaque(root).String("a") })
	rename := c.Record(5001, xdr.ProgramNFS, 14, func(w *xdr.Writer) { w.Opaque(root).String("b").Opaque(root).String("c") })
	for range 2 {
		for _, record := range [][]byte{remove, rename} {
			stream := f.connect(account)
			if err := stream.Send(record); err != nil {
				t.Fatal(err)
			}
			_, result, err := stream.Receive(5 * time.Second)
			if err != nil {
				t.Fatal(err)
			}
			f.want(0, result.Uint32(), nil)
		}
	}
	status, err := c.Remove(root, "a")
	f.want(2, status, err)
}

func TestAHandleStaysGoodAfterTheProgramStartsAgain(t *testing.T) {
	for _, kind := range []string{"apfs", "exfat"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t, kind)
			f.write("deep/a/b/open.txt", "start\n")
			c, root := f.mounted()
			file := f.lookup(c, root, "deep", "a", "b", "open.txt")
			folder := f.lookup(c, root, "deep", "a", "b")
			status, before, err := c.GetAttributes(file)
			f.ok(status, err)

			f.start(false)
			c = f.connect(account)
			status, after, err := c.GetAttributes(file)
			f.ok(status, err)
			if after.FileID != before.FileID {
				t.Fatalf("another number: %d, was %d", after.FileID, before.FileID)
			}
			status, err = c.Write(file, 6, []byte("after\n"), 2)
			f.ok(status, err)
			if f.content("deep/a/b/open.txt") != "start\nafter\n" {
				t.Fatalf("content %q", f.content("deep/a/b/open.txt"))
			}
			status, again, _, err := c.Lookup(folder, "open.txt")
			f.ok(status, err)
			status, attributes, err := c.GetAttributes(again)
			f.ok(status, err)
			if attributes.FileID != before.FileID {
				t.Fatalf("a name looked up again has another number")
			}
		})
	}
}

// git renames its new configuration into place; the computer then looks the file up under its new name.
func TestARenamedFileThatWasLookedUpStaysGoodAfterTheProgramStartsAgain(t *testing.T) {
	for _, kind := range []string{"apfs", "exfat"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t, kind)
			f.write("repo/config.lock", "settings")
			c, root := f.mounted()
			folder := f.lookup(c, root, "repo")
			f.lookup(c, folder, "config.lock")
			status, err := c.Rename(folder, "config.lock", folder, "config")
			f.ok(status, err)
			file := f.lookup(c, folder, "config")

			f.start(false)
			status, data, _, err := f.connect(account).Read(file, 0, 20)
			f.ok(status, err)
			if string(data) != "settings" {
				t.Fatalf("read %q", data)
			}
		})
	}
}

func TestOnADiskWithLastingNumbersARenamedFolderKeepsItsFilesHandles(t *testing.T) {
	f := newFixture(t, "apfs")
	f.write("one/two/f", "here")
	c, root := f.mounted()
	file := f.lookup(c, root, "one", "two", "f")

	if err := os.Rename(f.path("one"), f.path("uno")); err != nil {
		t.Fatal(err)
	}
	f.start(false)
	status, data, _, err := f.connect(account).Read(file, 0, 10)
	f.ok(status, err)
	if string(data) != "here" {
		t.Fatalf("read %q", data)
	}
}

func TestForgedAndStaleHandlesNameNothing(t *testing.T) {
	for _, kind := range []string{"apfs", "ext4", "exfat"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t, kind)
			f.write("f", "old")
			c, root := f.mounted()
			file := f.lookup(c, root, "f")

			forged := slices.Clone(file)
			forged[len(forged)-1] ^= 1
			status, _, err := c.GetAttributes(forged)
			f.want(70, status, err)

			status, err = c.Remove(root, "f")
			f.ok(status, err)
			time.Sleep(20 * time.Millisecond) // a new birth time, also on a disk that gives the number out again
			f.write("f", "new")
			status, _, err = c.GetAttributes(file)
			f.want(70, status, err)
		})
	}
}

func TestNothingLeadsOutOfTheSharedFolder(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "private"), []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, "apfs")
	f.write("sub/inside", "x")
	if err := os.Symlink(outside, f.path("out")); err != nil {
		t.Fatal(err)
	}
	c, root := f.mounted()

	// A link is given as it is written; the client follows it on its own computer.
	link := f.lookup(c, root, "out")
	status, target, err := c.ReadLink(link)
	f.ok(status, err)
	if target != outside {
		t.Fatalf("target %q", target)
	}
	status, _, _, err = c.Lookup(link, "private")
	f.want(20, status, err)
	status, data, _, err := c.Read(link, 0, 10)
	if err != nil || status == 0 {
		t.Fatalf("read through a link: %d %q %v", status, data, err)
	}
	// Above the shared folder there is only itself.
	_, above, _, err := c.Lookup(root, "..")
	if err != nil {
		t.Fatal(err)
	}
	status, a, err := c.GetAttributes(above)
	f.ok(status, err)
	status, b, err := c.GetAttributes(root)
	f.ok(status, err)
	if a.FileID != b.FileID {
		t.Fatal(".. led out of the shared folder")
	}
	for _, name := range []string{"a/b", "../x", "", "a\x00"} {
		status, _, _, err = c.Lookup(root, name)
		f.want(22, status, err)
		status, _, err = c.Create(root, name, nfstest.Guarded, 0o644, 0)
		f.want(22, status, err)
	}
	// A folder that is swapped for a link to outside while a client holds its handle.
	sub := f.lookup(c, root, "sub")
	if err := os.RemoveAll(f.path("sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, f.path("sub")); err != nil {
		t.Fatal(err)
	}
	status, _, _, err = c.Lookup(sub, "private")
	if err != nil || status == 0 {
		t.Fatalf("looked up outside: %d %v", status, err)
	}
	status, _, err = c.Create(sub, "made", nfstest.Guarded, 0o644, 0)
	if err != nil || status == 0 {
		t.Fatalf("created outside: %d %v", status, err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Fatalf("outside changed: %v", entries)
	}
}

// git makes its objects read-only when it creates them and writes them afterwards.
func TestAFileItsOwnerMadeReadOnlyCanStillBeWritten(t *testing.T) {
	f := newFixture(t, "apfs")
	c, root := f.mounted()
	status, file, err := c.Create(root, "object", nfstest.Guarded, 0o444, 0)
	f.ok(status, err)
	status, err = c.Write(file, 0, []byte("first"), 2)
	f.ok(status, err)

	f.start(false) // the file is no longer open
	c = f.connect(account)
	status, err = c.Write(file, 5, []byte(" second"), 2)
	f.ok(status, err)
	info, err := os.Stat(f.path("object"))
	if err != nil || info.Mode().Perm() != 0o444 || f.content("object") != "first second" {
		t.Fatalf("mode %v content %q %v", info.Mode(), f.content("object"), err)
	}
}

func TestAFolderThatIsGoneGivesErrorsAndComesBack(t *testing.T) {
	f := newFixture(t, "apfs")
	f.write("f", "x")
	c, root := f.mounted()
	if err := os.RemoveAll(f.folder); err != nil {
		t.Fatal(err)
	}
	if status := f.share.Look(); status.State != share.FolderGone {
		t.Fatalf("state %s", status.State)
	}
	status, _, err := c.GetAttributes(root)
	f.want(5, status, err)
	f.share.Look()
	if _, err := os.Stat(f.folder); err == nil {
		t.Fatal("made again though nobody asked")
	}
	if err := os.Mkdir(f.folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if status := f.share.Look(); status.State != share.OK {
		t.Fatalf("state %s", status.State)
	}
}

func TestANewFolderIsMadeOnlyWhenItIsShared(t *testing.T) {
	f := newFixture(t, "apfs")
	f.folder = filepath.Join(f.folder, "new", "shared")
	if status := f.start(false); status.State != share.FolderGone {
		t.Fatalf("state %s", status.State)
	}
	if status := f.start(true); status.State != share.OK {
		t.Fatalf("state %s", status.State)
	}
	if err := os.RemoveAll(f.folder); err != nil {
		t.Fatal(err)
	}
	if status := f.share.Look(); status.State != share.FolderGone {
		t.Fatalf("state %s", status.State)
	}
}

func TestAnotherDiskIsNeverServedInItsPlace(t *testing.T) {
	for _, kind := range []string{"ext4", "exfat"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t, kind)
			f.write("one/f", "x")
			c, root := f.mounted()
			file := f.lookup(c, root, "one", "f")

			for _, away := range []func(bool){
				func(on bool) {
					if on {
						f.disk.Swap("volume-two")
					} else {
						f.disk.Swap("volume-one")
					}
				},
				f.disk.Pull,
			} {
				// The folder's own disk is gone; what is at its path now must not be served.
				away(true)
				if err := os.Rename(f.folder, f.folder+"-away"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(f.folder, 0o755); err != nil {
					t.Fatal(err)
				}
				if status := f.share.Look(); status.State != share.DiskAway || status.Disk == "" {
					t.Fatalf("status %+v", status)
				}
				status, _, err := c.GetAttributes(file)
				f.want(5, status, err)
				status, _, err = c.Create(root, "x", nfstest.Guarded, 0o644, 0)
				f.want(5, status, err)
				if entries, _ := os.ReadDir(f.folder); len(entries) != 0 {
					t.Fatalf("written into the folder at its place: %v", entries)
				}
				// And back.
				if err := os.Remove(f.folder); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(f.folder+"-away", f.folder); err != nil {
					t.Fatal(err)
				}
				away(false)
				if status := f.share.Look(); status.State != share.OK {
					t.Fatalf("status %+v", status)
				}
				status, data, _, err := c.Read(file, 0, 10)
				f.ok(status, err)
				if string(data) != "x" {
					t.Fatalf("read %q", data)
				}
			}
		})
	}
}

func TestAFolderTheProgramMayNotListIsNotAllowed(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may list everything")
	}
	f := newFixture(t, "apfs")
	if err := os.Chmod(f.folder, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(f.folder, 0o755) })
	if status := f.share.Look(); status.State != share.NotAllowed {
		t.Fatalf("state %s", status.State)
	}
}

func TestAFolderCanBeEmptiedWhileItIsListed(t *testing.T) {
	f := newFixture(t, "apfs")
	const files = 600
	for i := range files {
		f.write("many/f"+strconv.Itoa(i), "")
	}
	c, root := f.mounted()
	many := f.lookup(c, root, "many")

	names, err := c.Names(many)
	if err != nil || len(names) != files {
		t.Fatalf("listed %d, %v", len(names), err)
	}
	seen := map[string]bool{}
	after, parts := uint64(0), 0
	for {
		status, entries, end, err := c.ReadDirectory(many, after, 4096)
		f.ok(status, err)
		parts++
		for _, e := range entries {
			after = e.Cookie
			if e.Name == "." || e.Name == ".." {
				continue
			}
			if seen[e.Name] {
				t.Fatalf("%s listed twice", e.Name)
			}
			seen[e.Name] = true
			status, err := c.Remove(many, e.Name)
			f.ok(status, err)
		}
		if end {
			break
		}
	}
	if len(seen) != files || parts < 10 {
		t.Fatalf("removed %d in %d parts", len(seen), parts)
	}
	status, err := c.RemoveFolder(root, "many")
	f.ok(status, err)
	status, _, _, err = c.ReadDirectory(root, 0, 90)
	f.want(10005, status, err)
}

func TestRenameAndLinksWorkAsOnADisk(t *testing.T) {
	f := newFixture(t, "apfs")
	c, root := f.mounted()
	status, a, err := c.MakeFolder(root, "a")
	f.ok(status, err)
	file := f.create(c, a, "f")
	status, err = c.Write(file, 0, []byte("data"), 0)
	f.ok(status, err)

	status, err = c.Rename(root, "a", root, "b")
	f.ok(status, err)
	// The handles from before the rename name the same things.
	status, data, _, err := c.Read(file, 0, 10)
	f.ok(status, err)
	if string(data) != "data" {
		t.Fatalf("read %q", data)
	}
	f.create(c, a, "g")
	if f.content("b/g") != "" {
		t.Fatal("made in another folder")
	}
	status, err = c.RemoveFolder(root, "b")
	f.want(66, status, err)
	status, err = c.Remove(root, "b")
	f.want(21, status, err)
	status, _, err = c.MakeLink(root, "l", "b/f")
	f.ok(status, err)
	if target, err := os.Readlink(f.path("l")); err != nil || target != "b/f" {
		t.Fatalf("link %q %v", target, err)
	}
	if status := f.share.Look(); status.State != share.OK {
		t.Fatalf("state %s", status.State)
	}
}
