package folder

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Flags of statfs (sys/mount.h).
const (
	mountReadOnly = 0x00000001
	mountLocal    = 0x00001000
	noWait        = 2
)

// The data of the system disk is a volume of its own, which the Finder shows as part of the system disk.
const systemData = "/System/Volumes/Data"

// Host is this Mac.
func Host() (*System, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	// A disk taken out of a Mac leaves the kernel's list at once, so there is nothing more to ask about it.
	attached := func(string) bool { return true }
	return &System{OS: "darwin", Home: home, Mounts: mounts, MountOf: mountOf, Volume: diskutil, Space: space, Attached: attached}, nil
}

func mountFrom(fs *syscall.Statfs_t) Mount {
	return Mount{
		Point: name(fs.Mntonname[:]), Source: name(fs.Mntfromname[:]), Type: name(fs.Fstypename[:]),
		ReadOnly: fs.Flags&mountReadOnly != 0, Local: fs.Flags&mountLocal != 0,
	}
}

func name(raw []int8) string {
	var b strings.Builder
	for _, c := range raw {
		if c == 0 {
			break
		}
		b.WriteByte(byte(c))
	}
	return b.String()
}

// mounts reads the kernel's list. It does not wait for a file system that does not answer.
func mounts() ([]Mount, error) {
	count, err := syscall.Getfsstat(nil, noWait)
	if err != nil {
		return nil, err
	}
	list := make([]syscall.Statfs_t, count+8)
	if count, err = syscall.Getfsstat(list, noWait); err != nil {
		return nil, err
	}
	result := make([]Mount, 0, count)
	for i := range list[:count] {
		result = append(result, mountFrom(&list[i]))
	}
	return result, nil
}

func mountOf(path string) (Mount, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(path, &fs); err != nil {
		return Mount{}, err
	}
	return mountFrom(&fs), nil
}

func space(path string) (uint64, uint64, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(path, &fs); err != nil {
		return 0, 0, err
	}
	return fs.Bavail * uint64(fs.Bsize), fs.Blocks * uint64(fs.Bsize), nil
}

// diskutil asks for the identity and the name of the volume mounted at a point.
func diskutil(mount Mount) (Volume, error) {
	fields, err := diskutilInfo(mount.Point)
	if err != nil {
		return Volume{}, err
	}
	volume := volumeFrom(fields, mount)
	if mount.Point == systemData {
		if system, err := diskutilInfo("/"); err == nil {
			volume.Name = system["VolumeName"].text
		}
	}
	return volume, nil
}

func diskutilInfo(point string) (map[string]plistValue, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "/usr/sbin/diskutil", "info", "-plist", point).Output()
	if err != nil {
		return nil, fmt.Errorf("diskutil did not describe a volume: %w", err)
	}
	fields, err := volumePlist(data)
	if err != nil {
		return nil, err
	}
	if fields["MountPoint"].text != point {
		return nil, errors.New("diskutil described another volume")
	}
	return fields, nil
}
