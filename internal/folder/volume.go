package folder

import (
	"path/filepath"
	"strings"
)

// volumeFrom reads the identity of a volume from what diskutil says about it. A volume without a UUID is known by its
// file system, name and size, which also stay when it is taken out and put in again.
func volumeFrom(fields map[string]plistValue, mount Mount) Volume {
	name := fields["VolumeName"].text
	if name == "" {
		name = filepath.Base(mount.Point)
	}
	if id := strings.ToLower(fields["VolumeUUID"].text); id != "" {
		return Volume{ID: id, Name: name}
	}
	return Volume{ID: mount.Type + ":" + name + ":" + fields["TotalSize"].text, Name: name}
}
