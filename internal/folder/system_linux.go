package folder

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// Host is this Linux computer.
func Host() (*System, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	system := &System{OS: "linux", Home: home, Mounts: mounts, Volume: volume, Configured: configured, Space: space, Attached: attached}
	system.MountOf = func(path string) (Mount, error) {
		list, err := mounts()
		if err != nil {
			return Mount{}, err
		}
		return holding(list, resolve(path)), nil
	}
	return system, nil
}

// mounts reads the kernel's list, which names a file system without touching it.
func mounts() ([]Mount, error) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	return parseMountInfo(string(data)), nil
}

func configured() []string {
	data, err := os.ReadFile("/etc/fstab")
	if err != nil {
		return nil
	}
	return parseFstab(string(data))
}

func space(path string) (uint64, uint64, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(path, &fs); err != nil {
		return 0, 0, err
	}
	size := uint64(fs.Frsize)
	if size == 0 {
		size = uint64(fs.Bsize)
	}
	return fs.Bavail * size, fs.Blocks * size, nil
}

// attached says whether udev still lists the device of a volume. A volume without a UUID cannot be asked about.
func attached(volume string) bool {
	if strings.ContainsRune(volume, ':') {
		return true
	}
	_, err := os.Lstat("/dev/disk/by-uuid/" + volume)
	return err == nil
}

// volume is known by the UUID of its file system, which udev lists for every device.
func volume(mount Mount) (Volume, error) {
	name := linked("/dev/disk/by-label", mount.Source)
	if name == "" {
		name = mountName(mount.Point)
	}
	if id := linked("/dev/disk/by-uuid", mount.Source); id != "" {
		return Volume{ID: id, Name: name}, nil
	}
	// A file system without a UUID, such as ZFS: the identity the kernel gives it lasts.
	var fs syscall.Statfs_t
	if err := syscall.Statfs(mount.Point, &fs); err != nil {
		return Volume{}, err
	}
	id := mount.Type + ":" + strconv.FormatUint(uint64(uint32(fs.Fsid.X__val[0])), 16) + strconv.FormatUint(uint64(uint32(fs.Fsid.X__val[1])), 16)
	return Volume{ID: id, Name: name}, nil
}
