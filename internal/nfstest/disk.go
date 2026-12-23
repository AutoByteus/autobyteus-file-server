package nfstest

import (
	"runtime"
	"sync"

	"github.com/AutoByteus/autobyteus-file-server/internal/folder"
)

// Disk stands for the disk a test's folder is on: a test can take it away, or put another in its place.
type Disk struct {
	mu       sync.Mutex
	volume   string
	kind     string
	unpluged bool
}

// NewDisk is a disk with the identity volume and the file system kind, such as "apfs" or "exfat".
func NewDisk(volume, kind string) *Disk { return &Disk{volume: volume, kind: kind} }

// Swap puts another volume where this one was; "" puts the first back.
func (d *Disk) Swap(volume string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.volume = volume
}

// Pull takes the device away while it stays mounted, as a pulled cable does on Linux; false puts it back.
func (d *Disk) Pull(pulled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.unpluged = pulled
}

func (d *Disk) state() (string, string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.volume, d.kind, d.unpluged
}

// System answers about any folder that it is on this disk.
func (d *Disk) System() *folder.System {
	mount := func() folder.Mount {
		_, kind, _ := d.state()
		return folder.Mount{Point: "/", Type: kind, Local: true}
	}
	return &folder.System{
		OS:      runtime.GOOS,
		Home:    "/nonexistent",
		Mounts:  func() ([]folder.Mount, error) { return []folder.Mount{mount()}, nil },
		MountOf: func(string) (folder.Mount, error) { return mount(), nil },
		Volume: func(folder.Mount) (folder.Volume, error) {
			volume, _, _ := d.state()
			return folder.Volume{ID: volume, Name: "Test Disk"}, nil
		},
		Space:    func(string) (uint64, uint64, error) { return 1 << 30, 1 << 40, nil },
		Attached: func(string) bool { _, _, pulled := d.state(); return !pulled },
	}
}
