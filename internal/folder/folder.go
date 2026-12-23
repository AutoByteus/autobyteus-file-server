// Package folder answers what may be shared and where it is: which folder, on which disk, and whether that disk is there.
// It asks the system only what needs no permission from macOS.
package folder

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// SharedLocation is where shared folders appear on every computer of the owner.
const SharedLocation = "/Volumes/autobyteus-files"

// Mount is one entry of the system's mount table.
type Mount struct {
	Point    string // where it is mounted
	Source   string // the device mounted there
	Type     string // the file system
	ReadOnly bool
	Local    bool // a disk of this computer
}

// Volume is the disk behind a mount.
type Volume struct {
	ID   string // the same after a restart and after the disk was taken out and put in again
	Name string
}

// System is what this computer says about its folders and disks. Host gives the real one.
type System struct {
	OS     string // "darwin" or "linux"
	Home   string
	Mounts func() ([]Mount, error)
	// MountOf gives the mount that holds an existing path.
	MountOf func(path string) (Mount, error)
	Volume  func(Mount) (Volume, error)
	// Configured lists where the system is set to mount disks (Linux: /etc/fstab).
	Configured func() []string
	// Space gives the free and the total bytes of the file system holding an existing path.
	Space func(path string) (free, total uint64, err error)
	// Attached says whether the device of a volume is still plugged in. A pulled disk can stay mounted on Linux.
	Attached func(volume string) bool
}

// Place is where a folder is, and whether its disk is there.
type Place struct {
	Mount   string // where its disk belongs
	Disk    string // the disk's name
	Volume  string // its lasting identity; empty when the disk is not there
	Type    string // its file system
	Present bool
}

// Locate says which disk a folder is on. The folder itself need not exist; a disk that belongs somewhere and is not
// there is reported as absent, never as the disk underneath.
func (s *System) Locate(path string) (Place, error) {
	resolved := resolve(path)
	existing := existingAncestor(resolved)
	if expected := s.belongs(resolved); expected != "" {
		mounts, err := s.Mounts()
		if err != nil {
			return Place{}, err
		}
		if !mountedAt(mounts, expected) {
			return Place{Mount: expected, Disk: filepath.Base(expected)}, nil
		}
	}
	mount, err := s.MountOf(existing)
	if err != nil {
		return Place{}, err
	}
	volume, err := s.Volume(mount)
	if err != nil {
		return Place{}, err
	}
	return Place{Mount: mount.Point, Disk: volume.Name, Volume: volume.ID, Type: mount.Type, Present: true}, nil
}

// belongs is the place where a disk has to be mounted for this path to be on it, or empty for an ordinary path.
func (s *System) belongs(path string) string {
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	first := func(n int) string { return "/" + strings.Join(parts[:n], "/") }
	switch s.OS {
	case "darwin":
		if len(parts) >= 2 && parts[0] == "Volumes" {
			return first(2)
		}
	case "linux":
		best := ""
		if s.Configured != nil {
			for _, point := range s.Configured() {
				if point != "/" && within(point, path) && len(point) > len(best) {
					best = point
				}
			}
		}
		switch {
		case best != "":
			return best
		case len(parts) >= 3 && parts[0] == "media":
			return first(3)
		case len(parts) >= 4 && parts[0] == "run" && parts[1] == "media":
			return first(4)
		case len(parts) >= 2 && parts[0] == "mnt" && emptyOrMissing(first(2)):
			// A folder with files in it under /mnt is an ordinary folder; an empty one is where a disk goes.
			return first(2)
		}
	}
	return ""
}

// emptyOrMissing looks into a mount point under /mnt, which no system protects.
func emptyOrMissing(path string) bool {
	dir, err := os.Open(path)
	if err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	defer dir.Close()
	_, err = dir.Readdirnames(1)
	return errors.Is(err, io.EOF)
}

func mountedAt(mounts []Mount, point string) bool {
	for _, mount := range mounts {
		if mount.Point == point {
			return true
		}
	}
	return false
}

// within says whether path is root or inside it.
func within(root, path string) bool {
	return path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/")
}

// resolve follows the links of the part of a path that exists and keeps the rest as given.
func resolve(path string) string {
	existing := existingAncestor(path)
	real, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return path
	}
	rest, err := filepath.Rel(existing, path)
	if err != nil {
		return path
	}
	return filepath.Join(real, rest)
}

func existingAncestor(path string) string {
	for path != "/" {
		_, err := os.Lstat(path)
		if err == nil || !(errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)) {
			return path
		}
		path = filepath.Dir(path)
	}
	return path
}

// Disk is an external disk a folder to share can be chosen on.
type Disk struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	FreeBytes uint64 `json:"freeBytes"`
	SizeBytes uint64 `json:"sizeBytes"`
}

// Disks lists the external disks that can be written to.
func (s *System) Disks() ([]Disk, error) {
	mounts, err := s.Mounts()
	if err != nil {
		return nil, err
	}
	disks := []Disk{}
	for _, mount := range mounts {
		if !s.external(mount) {
			continue
		}
		free, total, err := s.Space(mount.Point)
		if err != nil {
			continue // taken out while being listed
		}
		volume, err := s.Volume(mount)
		if err != nil {
			continue
		}
		disks = append(disks, Disk{Name: volume.Name, Path: mount.Point, FreeBytes: free, SizeBytes: total})
	}
	return disks, nil
}

func (s *System) external(mount Mount) bool {
	if !mount.Local || mount.ReadOnly || within(SharedLocation, mount.Point) || strings.HasPrefix(filepath.Base(mount.Point), ".") {
		return false
	}
	if s.OS == "darwin" {
		return strings.HasPrefix(mount.Point, "/Volumes/")
	}
	if mount.Type == "squashfs" {
		return false
	}
	for _, root := range []string{"/media/", "/run/media/", "/mnt/"} {
		if strings.HasPrefix(mount.Point, root) {
			return true
		}
	}
	if s.Configured != nil {
		for _, point := range s.Configured() {
			if point == mount.Point && point != "/" && !within("/boot", point) {
				return true
			}
		}
	}
	return false
}
