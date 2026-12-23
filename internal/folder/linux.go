package folder

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// parseMountInfo reads /proc/self/mountinfo (proc(5)).
func parseMountInfo(data string) []Mount {
	var mounts []Mount
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		separator := -1
		for i := 6; i < len(fields); i++ {
			if fields[i] == "-" {
				separator = i
				break
			}
		}
		if separator < 0 || separator+2 >= len(fields) {
			continue
		}
		source := unescape(fields[separator+2])
		mounts = append(mounts, Mount{
			Point: unescape(fields[4]), Source: source, Type: fields[separator+1],
			ReadOnly: hasOption(fields[5], "ro"), Local: strings.HasPrefix(source, "/dev/"),
		})
	}
	return mounts
}

// parseFstab gives the places where disks are set to be mounted.
func parseFstab(data string) []string {
	var points []string
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || strings.HasPrefix(fields[0], "#") || !strings.HasPrefix(fields[1], "/") {
			continue
		}
		points = append(points, filepath.Clean(unescape(fields[1])))
	}
	return points
}

func hasOption(options, name string) bool {
	for _, option := range strings.Split(options, ",") {
		if option == name {
			return true
		}
	}
	return false
}

// unescape turns the kernel's \040 and the like back into the bytes they stand for.
func unescape(value string) string {
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] == '\\' && i+3 < len(value) {
			if n, err := strconv.ParseUint(value[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(value[i])
	}
	return b.String()
}

// holding is the mount a path without links is on: the last listed one of the longest matching points.
func holding(mounts []Mount, path string) Mount {
	var found Mount
	for _, mount := range mounts {
		if within(mount.Point, path) && len(mount.Point) >= len(found.Point) {
			found = mount
		}
	}
	return found
}

// linked is the name in a folder of device links (by-uuid, by-label) that leads to the device.
func linked(directory, device string) string {
	target, err := filepath.EvalSymlinks(device)
	if err != nil {
		return ""
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if real, err := filepath.EvalSymlinks(filepath.Join(directory, entry.Name())); err == nil && real == target {
			return labelText(entry.Name())
		}
	}
	return ""
}

// labelText undoes udev's \x20 and the like.
func labelText(name string) string {
	var b strings.Builder
	for i := 0; i < len(name); i++ {
		if name[i] == '\\' && i+3 < len(name) && name[i+1] == 'x' {
			if n, err := strconv.ParseUint(name[i+2:i+4], 16, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(name[i])
	}
	return b.String()
}

func mountName(point string) string {
	if point == "/" {
		return "/"
	}
	return filepath.Base(point)
}
