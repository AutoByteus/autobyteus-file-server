package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AutoByteus/autobyteus-file-server/internal/folder"
	"github.com/AutoByteus/autobyteus-file-server/internal/nfstest"
)

// command runs the program as the extension does: settings and life on standard input, lines on standard output.
type command struct {
	input  io.WriteCloser
	output *bufio.Reader
	ended  chan error
}

func start(t *testing.T, settings string, args ...string) *command {
	t.Helper()
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	c := &command{input: inWrite, output: bufio.NewReader(outRead), ended: make(chan error, 1)}
	go func() {
		c.ended <- run(args, inRead, outWrite)
		outWrite.Close()
	}()
	go inWrite.Write([]byte(settings))
	t.Cleanup(func() { inWrite.Close() })
	return c
}

func (c *command) line(t *testing.T, into any) {
	t.Helper()
	line, err := c.output.ReadBytes('\n')
	if err != nil {
		t.Fatal(err, <-c.ended)
	}
	if err := json.Unmarshal(line, into); err != nil {
		t.Fatal(err)
	}
}

func (c *command) end(t *testing.T) {
	t.Helper()
	c.input.Close()
	go io.Copy(io.Discard, c.output)
	select {
	case err := <-c.ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not end when its input closed")
	}
}

// Socket paths are short: a long one does not fit into the address of a Unix socket.
func sockets(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "afs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// carry joins the door's socket to the share's, as the two nodes' carriers do.
func carry(t *testing.T, door, share, opening string) (cut func()) {
	t.Helper()
	near, err := net.Dial("unix", door)
	if err != nil {
		t.Fatal(err)
	}
	far, err := net.Dial("unix", share)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := far.Write([]byte(opening + "\n")); err != nil {
		t.Fatal(err)
	}
	go io.Copy(far, near)
	go io.Copy(near, far)
	cut = func() { near.Close(); far.Close() }
	t.Cleanup(cut)
	return cut
}

const token = "0123456789abcdef0123456789abcdef"

func TestASharedFolderIsUsedThroughTheDoor(t *testing.T) {
	system, err := folder.Host()
	if err != nil {
		t.Fatal(err)
	}
	shared, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	place, err := system.Locate(shared)
	if err != nil || !place.Present {
		t.Fatal(place, err)
	}
	dir := sockets(t)
	shareSocket, doorSocket := filepath.Join(dir, "share"), filepath.Join(dir, "door")

	settings, _ := json.Marshal(map[string]string{"name": "projects", "folder": shared, "volume": place.Volume, "secret": "a secret made for this share"})
	sharing := start(t, string(settings), "share", "--socket", shareSocket)
	var status struct {
		State, Disk, Mount, Volume string
		FreeBytes, SizeBytes       uint64
	}
	sharing.line(t, &status)
	if status.State != "ok" || status.Volume != place.Volume || status.SizeBytes == 0 || status.Disk == "" || status.Mount == "" {
		t.Fatalf("status %+v", status)
	}

	reaching := start(t, `{"token":"`+token+`"}`, "door", "--socket", doorSocket)
	var listening struct{ Port int }
	reaching.line(t, &listening)
	if info, err := os.Stat(doorSocket); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket %v %v", info, err)
	}
	opening := `{"uid":` + strconv.Itoa(os.Getuid()) + `,"gid":` + strconv.Itoa(os.Getgid()) + `,"token":"` + token + `","system":"` + runtime.GOOS + `"}`
	cut := carry(t, doorSocket, shareSocket, opening)

	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(listening.Port)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := nfstest.New(conn, uint32(os.Getuid()))
	code, root, err := client.Mount("/" + token)
	if err != nil || code != 0 {
		t.Fatal(code, err)
	}
	code, file, err := client.Create(root, "note", nfstest.Guarded, 0o640, 0)
	if err != nil || code != 0 {
		t.Fatal(code, err)
	}
	content := bytes.Repeat([]byte("0123456789abcdef"), 1<<16) // 1 MB, the largest write
	for i := range 8 {
		if code, err = client.Write(file, uint64(i*len(content)), content, 0); err != nil || code != 0 {
			t.Fatal(code, err)
		}
	}
	// A new stream takes the place of a lost one; the handles stay.
	cut()
	carry(t, doorSocket, shareSocket, opening)
	for i := range 8 {
		code, data, _, err := client.Read(file, uint64(i*len(content)), 1<<20)
		if err != nil || code != 0 || !bytes.Equal(data, content) {
			t.Fatal(i, code, len(data), err)
		}
	}
	if info, err := os.Stat(filepath.Join(shared, "note")); err != nil || info.Size() != 8<<20 || info.Mode().Perm() != 0o640 {
		t.Fatal(info, err)
	}
	sharing.end(t)
	reaching.end(t)
	if _, err := net.Dial("unix", shareSocket); err == nil {
		t.Fatal("still listening")
	}
}

func TestCheckLookAndDisksAnswerOnce(t *testing.T) {
	output := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := run(args, strings.NewReader(""), &out); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out.String())
	}
	if got := output("check", "/"); got != `{"refused":{"code":"systemDisk"}}` {
		t.Fatal(got)
	}
	if got := output("check", "relative"); got != `{"refused":{"code":"notFull"}}` {
		t.Fatal(got)
	}
	if got := output("look", t.TempDir()); got != `{"allowed":true}` {
		t.Fatal(got)
	}
	if got := output("disks"); !strings.HasPrefix(got, "[") {
		t.Fatal(got)
	}
	if got := output("version"); got != "development" {
		t.Fatal(got)
	}
}

func TestErrorsNameNoFiles(t *testing.T) {
	_, err := os.Open("/nonexistent/a private name")
	if got := withoutNames(err); strings.Contains(got, "private") {
		t.Fatal(got)
	}
	if err := run([]string{"share"}, strings.NewReader(""), io.Discard); err == nil || !strings.HasPrefix(err.Error(), "usage") {
		t.Fatal(err)
	}
}
