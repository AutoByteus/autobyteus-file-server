// Command autobyteus-file-server serves a shared folder and reaches one on another computer. AutoByteus's Shared File
// System extension runs it; each long-running command ends when its standard input closes.
//
//	check <folder>               may this folder be shared
//	disks                        external disks
//	share --socket <s> [--make]  serve the folder described on standard input
//	door --socket <s>            the local port the operating system mounts
//	look <path>                  may AutoByteus open this folder
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/AutoByteus/autobyteus-file-server/internal/door"
	"github.com/AutoByteus/autobyteus-file-server/internal/folder"
	"github.com/AutoByteus/autobyteus-file-server/internal/nfs"
	"github.com/AutoByteus/autobyteus-file-server/internal/share"
)

// Set by the release build.
var version = "development"

const usage = "usage: autobyteus-file-server check <folder> | disks | share --socket <path> [--make] | door --socket <path> | look <path> | version"

func main() {
	signal.Ignore(syscall.SIGPIPE) // the reader of standard output may be gone; standard input says so too
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "autobyteus-file-server: "+withoutNames(err))
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch command, rest := args[0], args[1:]; {
	case command == "version" && len(rest) == 0:
		_, err := fmt.Fprintln(out, version)
		return err
	case command == "check" && len(rest) == 1:
		return check(rest[0], out)
	case command == "disks" && len(rest) == 0:
		return disks(out)
	case command == "share" && len(rest) >= 2 && rest[0] == "--socket" && (len(rest) == 2 || len(rest) == 3 && rest[2] == "--make"):
		return serveShare(rest[1], len(rest) == 3, in, out)
	case command == "door" && len(rest) == 2 && rest[0] == "--socket":
		return serveDoor(rest[1], in, out)
	case command == "look" && len(rest) == 1:
		return look(rest[0], out)
	}
	return errors.New(usage)
}

// withoutNames drops the file names that system errors carry: they are the user's, and this goes into logs.
func withoutNames(err error) string {
	var path *fs.PathError
	if errors.As(err, &path) {
		return path.Op + ": " + path.Err.Error()
	}
	var link *os.LinkError
	if errors.As(err, &link) {
		return link.Op + ": " + link.Err.Error()
	}
	return err.Error()
}

func check(path string, out io.Writer) error {
	system, err := folder.Host()
	if err != nil {
		return err
	}
	result, refusal, err := system.Check(path)
	if err != nil {
		return err
	}
	if refusal != nil {
		return json.NewEncoder(out).Encode(map[string]*folder.Refusal{"refused": refusal})
	}
	return json.NewEncoder(out).Encode(result)
}

func disks(out io.Writer) error {
	system, err := folder.Host()
	if err != nil {
		return err
	}
	list, err := system.Disks()
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(list)
}

func look(path string, out io.Writer) error {
	return json.NewEncoder(out).Encode(map[string]bool{"allowed": !refused(path)})
}

// refused says whether the system refuses to let this program list the folder. Any other failure is not a refusal.
func refused(path string) bool {
	dir, err := os.Open(path)
	if err == nil {
		defer dir.Close()
		_, err = dir.Readdirnames(1)
	}
	return errors.Is(err, fs.ErrPermission)
}

// standard reads the settings a long-running command gets on standard input, and ends the context when the input closes
// or the program is asked to stop.
func standard(in io.Reader, settings any) (context.Context, context.CancelFunc, error) {
	decoder := json.NewDecoder(in)
	if err := decoder.Decode(settings); err != nil {
		return nil, nil, errors.New("the settings on standard input could not be read")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		io.Copy(io.Discard, io.MultiReader(decoder.Buffered(), in))
		cancel()
	}()
	return ctx, cancel, nil
}

// listen opens the socket the node's carrier connects to, for this account only.
func listen(path string) (net.Listener, error) {
	if info, err := os.Lstat(path); err == nil && info.Mode()&fs.ModeSocket != 0 {
		os.Remove(path)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		listener.Close()
		return nil, err
	}
	return listener, nil
}

func accept(listener net.Listener, serve func(net.Conn)) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go serve(conn)
	}
}

func serveShare(socket string, mayMake bool, in io.Reader, out io.Writer) error {
	var settings struct {
		Name   string `json:"name"`
		Folder string `json:"folder"`
		Volume string `json:"volume"`
		Secret string `json:"secret"`
	}
	ctx, cancel, err := standard(in, &settings)
	if err != nil {
		return err
	}
	defer cancel()
	system, err := folder.Host()
	if err != nil {
		return err
	}
	served, err := share.New(system, share.Options{Folder: settings.Folder, Volume: settings.Volume, Secret: []byte(settings.Secret), Make: mayMake})
	if err != nil {
		return err
	}
	syscall.Umask(0) // files get the mode the client asked for
	listener, err := listen(socket)
	if err != nil {
		return err
	}
	defer listener.Close()
	server := nfs.NewServer(served)
	go accept(listener, server.Serve)

	watched := make(chan struct{})
	go func() {
		defer close(watched)
		lines := json.NewEncoder(out)
		served.Watch(ctx, func(status share.Status) { lines.Encode(status) })
	}()
	<-ctx.Done()
	select {
	case <-watched:
	case <-time.After(5 * time.Second): // opening may still wait for the user's answer to macOS
	}
	return nil
}

func serveDoor(socket string, in io.Reader, out io.Writer) error {
	var settings struct {
		Token string `json:"token"`
	}
	ctx, cancel, err := standard(in, &settings)
	if err != nil {
		return err
	}
	defer cancel()
	var keep time.Duration // only macOS, told to remember no files, asks what a file is like at every read
	if runtime.GOOS == "darwin" {
		keep = 50 * time.Millisecond
	}
	local, err := door.New(settings.Token, keep)
	if err != nil {
		return err
	}
	defer local.Close()
	listener, err := listen(socket)
	if err != nil {
		return err
	}
	defer listener.Close()
	go accept(listener, local.Attach)
	go local.Serve()
	if err := json.NewEncoder(out).Encode(map[string]int{"port": local.Port()}); err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}
