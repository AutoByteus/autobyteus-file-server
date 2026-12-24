package folder

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// computer is a stand-in with real folders: a home with keys in it, and a list of mounts a test chooses. Its folders are
// made beside the package, because the usual temporary folders are system folders.
type computer struct {
	system *System
	work   string
	home   string
	mounts []Mount
}

func newComputer(t *testing.T, os_ string) *computer {
	t.Helper()
	made, err := os.MkdirTemp(".", "test-folders-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(made, "locked"), 0o755); os.RemoveAll(made) })
	work, err := filepath.Abs(made)
	if err != nil {
		t.Fatal(err)
	}
	work, err = filepath.EvalSymlinks(work)
	if err != nil {
		t.Fatal(err)
	}
	c := &computer{work: work, home: filepath.Join(work, "home"), mounts: []Mount{{Point: "/", Type: "apfs", Local: true}}}
	c.make(t, "home/.ssh", "home/Documents/project", "home/Library/Keychains", "home/.autobyteus", "disk/data")
	c.system = &System{
		OS: os_, Home: c.home,
		Mounts:  func() ([]Mount, error) { return c.mounts, nil },
		MountOf: func(path string) (Mount, error) { return holding(c.mounts, path), nil },
		Volume: func(m Mount) (Volume, error) {
			return Volume{ID: "id-of-" + m.Point, Name: filepath.Base(m.Point)}, nil
		},
		Space:    func(string) (uint64, uint64, error) { return 100, 1000, nil },
		Attached: func(string) bool { return true },
	}
	return c
}

func (c *computer) make(t *testing.T, folders ...string) {
	t.Helper()
	for _, folder := range folders {
		if err := os.MkdirAll(filepath.Join(c.work, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func (c *computer) refusal(t *testing.T, path string) *Refusal {
	t.Helper()
	result, refusal, err := c.system.Check(path)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if refusal == nil {
		t.Fatalf("%s may be shared: %+v", path, result)
	}
	return refusal
}

func (c *computer) refused(t *testing.T, path string, want Refusal) {
	t.Helper()
	if got := c.refusal(t, path); !reflect.DeepEqual(*got, want) {
		t.Fatalf("%s: %+v, want %+v", path, *got, want)
	}
}

func TestAnOrdinaryFolderMayBeShared(t *testing.T) {
	for _, system := range []string{"darwin", "linux"} {
		c := newComputer(t, system)
		project := filepath.Join(c.home, "Documents/project")
		for _, given := range []string{project, project + "/", "~/Documents/project"} {
			result, refusal, err := c.system.Check(given)
			want := Result{Exists: true, Disk: "/", FreeBytes: 100, SizeBytes: 1000, Volume: "id-of-/"}
			if err != nil || refusal != nil || result != want {
				t.Fatalf("%s %s: %+v %+v %v", system, given, result, refusal, err)
			}
		}
		result, refusal, err := c.system.Check(filepath.Join(c.home, "new/shared"))
		if err != nil || refusal != nil || result.Exists {
			t.Fatalf("a new folder: %+v %+v %v", result, refusal, err)
		}
		if _, err := os.Stat(filepath.Join(c.home, "new")); err == nil {
			t.Fatal("checking made the folder")
		}
	}
}

func TestPathsThatAreNeverShared(t *testing.T) {
	for _, system := range []string{"darwin", "linux"} {
		c := newComputer(t, system)
		for _, path := range []string{"", "projects", "./x"} {
			c.refused(t, path, Refusal{Code: "notFull"})
		}
		c.refused(t, "/", Refusal{Code: "systemDisk"})
		c.refused(t, "/x/..", Refusal{Code: "systemDisk"})
		for _, path := range []string{SharedLocation, SharedLocation + "/projects"} {
			c.refused(t, path, Refusal{Code: "sharedLocation"})
		}
		for _, path := range []string{"/etc", "/usr/local/share", "/tmp/x", "/var/log", "/dev"} {
			c.refused(t, path, Refusal{Code: "system", Path: path})
		}
	}
	mac := newComputer(t, "darwin")
	for _, path := range []string{"/Volumes", "/System/Library", "/Library", "/private/etc", "/Applications"} {
		mac.refused(t, path, Refusal{Code: "system", Path: path})
	}
	linux := newComputer(t, "linux")
	for _, path := range []string{"/mnt", "/media", "/media/tom", "/run", "/run/media", "/run/media/tom", "/boot", "/root"} {
		linux.refused(t, path, Refusal{Code: "system", Path: path})
	}
}

func TestPlacesOfKeysAreNeverShared(t *testing.T) {
	for _, system := range []string{"darwin", "linux"} {
		c := newComputer(t, system)
		for _, name := range []string{".ssh", ".ssh/old", ".gnupg", ".config/gh", ".autobyteus/server-data", ".netrc",
			"Library/Keychains", "Library/Application Support/x"} {
			path := filepath.Join(c.home, name)
			c.refused(t, path, Refusal{Code: "keys", Path: path})
		}
		c.refused(t, c.home, Refusal{Code: "containsKeys", Path: c.home, Found: ".ssh"})
		c.refused(t, c.work, Refusal{Code: "containsKeys", Path: c.work, Found: "home/.ssh"})
		library := filepath.Join(c.home, "Library")
		c.refused(t, library, Refusal{Code: "containsKeys", Path: library, Found: "Keychains"})
		// A link that leads there is judged by where it leads.
		link := filepath.Join(c.work, "disk/link")
		if err := os.Symlink(filepath.Join(c.home, ".ssh"), link); err != nil {
			t.Fatal(err)
		}
		c.refused(t, link, Refusal{Code: "keys", Path: link})
	}
	mac := newComputer(t, "darwin")
	upper := filepath.Join(mac.home, ".SSH")
	mac.refused(t, upper, Refusal{Code: "keys", Path: upper})
	// The home folder is refused even when no key place is in it.
	bare := newComputer(t, "linux")
	for _, name := range []string{".ssh", "Library", ".autobyteus"} {
		os.RemoveAll(filepath.Join(bare.home, name))
	}
	bare.refused(t, bare.home, Refusal{Code: "containsKeys", Path: bare.home, Found: ".ssh"})
}

func TestAWholeDiskAndAMissingDisk(t *testing.T) {
	c := newComputer(t, "linux")
	disk := filepath.Join(c.work, "disk")
	c.mounts = append(c.mounts, Mount{Point: disk, Type: "ext4", Local: true})
	c.refused(t, disk, Refusal{Code: "wholeDisk", Path: disk, Example: disk + "/shared"})
	if result, refusal, _ := c.system.Check(disk + "/data"); refusal != nil || result.Disk != "disk" || result.Volume != "id-of-"+disk {
		t.Fatalf("on a disk: %+v %+v", result, refusal)
	}
	// Set to be mounted, but not there: the folder is never made on the disk underneath.
	missing := filepath.Join(c.work, "backup")
	c.system.Configured = func() []string { return []string{"/", missing} }
	c.refused(t, missing+"/shared", Refusal{Code: "noDisk", Mount: missing})
	for path, mount := range map[string]string{
		"/media/tom/Stick/x":     "/media/tom/Stick",
		"/run/media/tom/Stick":   "/run/media/tom/Stick",
		"/mnt/nothing-there/abc": "/mnt/nothing-there",
	} {
		c.refused(t, path, Refusal{Code: "noDisk", Mount: mount})
	}

	mac := newComputer(t, "darwin")
	mac.refused(t, "/Volumes/NotThere/shared", Refusal{Code: "noDisk", Mount: "/Volumes/NotThere"})
}

func TestAFolderOnANetworkDriveIsNotShared(t *testing.T) {
	linux := newComputer(t, "linux")
	drive := filepath.Join(linux.work, "disk")
	mountedAs := func(kind, source string) {
		linux.mounts = []Mount{{Point: "/", Type: "ext4", Local: true}, {Point: drive, Source: source, Type: kind}}
	}
	for _, kind := range []string{"nfs", "nfs4", "cifs", "smb3", "ceph", "davfs", "9p", "fuse.sshfs", "fuse.davfs",
		"fuse.rclone", "fuse.glusterfs"} {
		mountedAs(kind, "nas:/export")
		// Also the drive itself: it is not called a whole disk, which would ask for a folder on it.
		for _, path := range []string{drive, drive + "/data", drive + "/new/shared"} {
			linux.refused(t, path, Refusal{Code: "networkDrive", Path: path})
		}
	}
	// A link that leads there is judged by where it leads.
	mountedAs("nfs4", "nas:/export")
	link := filepath.Join(linux.home, "nas")
	if err := os.Symlink(drive+"/data", link); err != nil {
		t.Fatal(err)
	}
	linux.refused(t, link, Refusal{Code: "networkDrive", Path: link})
	// ZFS has no device under /dev and is a disk of this computer.
	mountedAs("zfs", "tank/data")
	if _, refusal, err := linux.system.Check(drive + "/data"); refusal != nil || err != nil {
		t.Fatalf("a folder on ZFS: %+v %v", refusal, err)
	}

	// A Mac says which mounts are its own disks. Its usual file system takes a path typed in another case.
	mac := newComputer(t, "darwin")
	shared := filepath.Join(mac.work, "disk")
	mac.mounts = append(mac.mounts, Mount{Point: shared, Source: "nas:/export", Type: "smbfs"})
	for _, path := range []string{shared, shared + "/data", filepath.Join(mac.work, "DISK", "data")} {
		mac.refused(t, path, Refusal{Code: "networkDrive", Path: path})
	}
}

func TestAFolderThatCannotBeWritten(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write everywhere")
	}
	c := newComputer(t, "linux")
	locked := filepath.Join(c.work, "locked")
	c.make(t, "locked")
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	c.refused(t, locked, Refusal{Code: "notWritable", Path: locked})
	c.refused(t, locked+"/new", Refusal{Code: "notWritable", Path: locked + "/new"})
	file := filepath.Join(c.work, "disk/file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c.refused(t, file, Refusal{Code: "notWritable", Path: file})
	readOnly := filepath.Join(c.work, "disk")
	c.mounts = append(c.mounts, Mount{Point: readOnly, Type: "squashfs", ReadOnly: true, Local: true})
	c.refused(t, readOnly+"/data", Refusal{Code: "notWritable", Path: readOnly + "/data"})
}

func TestTheDisksAreTheExternalOnesThatCanBeWritten(t *testing.T) {
	mac := newComputer(t, "darwin")
	mac.mounts = append(mac.mounts,
		Mount{Point: "/Volumes/BigDisk", Type: "apfs", Local: true},
		Mount{Point: "/Volumes/Image", Type: "hfs", Local: true, ReadOnly: true},
		Mount{Point: "/Volumes/.timemachine", Type: "apfs", Local: true},
		Mount{Point: "/Volumes/server", Type: "smbfs"},
		Mount{Point: SharedLocation + "/projects", Type: "nfs", Local: true},
	)
	linux := newComputer(t, "linux")
	linux.system.Configured = func() []string { return []string{"/", "/boot", "/boot/efi", "/data"} }
	linux.mounts = append(linux.mounts,
		Mount{Point: "/boot/efi", Type: "vfat", Local: true},
		Mount{Point: "/data", Type: "ext4", Local: true},
		Mount{Point: "/media/tom/Stick", Type: "exfat", Local: true},
		Mount{Point: "/snap/x/1", Type: "squashfs", Local: true},
		Mount{Point: "/mnt/nas", Type: "nfs4"},
	)
	for system, want := range map[*computer][]string{mac: {"/Volumes/BigDisk"}, linux: {"/data", "/media/tom/Stick"}} {
		disks, err := system.system.Disks()
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, disk := range disks {
			paths = append(paths, disk.Path)
		}
		if !reflect.DeepEqual(paths, want) {
			t.Fatalf("%v, want %v", paths, want)
		}
	}
}

func TestMountListsAreRead(t *testing.T) {
	mounts := parseMountInfo("36 35 98:0 /mnt1 /mnt/big\\040disk rw,noatime master:1 - ext4 /dev/sda1 rw\n" +
		"40 36 8:1 / /media/tom/Stick ro,nosuid - exfat /dev/sdb1 rw\n" +
		"41 36 0:40 / /srv/nas rw - nfs4 nas:/export rw\nbroken line\n")
	want := []Mount{
		{Point: "/mnt/big disk", Source: "/dev/sda1", Type: "ext4", Local: true},
		{Point: "/media/tom/Stick", Source: "/dev/sdb1", Type: "exfat", ReadOnly: true, Local: true},
		{Point: "/srv/nas", Source: "nas:/export", Type: "nfs4"},
	}
	if !reflect.DeepEqual(mounts, want) {
		t.Fatalf("%+v", mounts)
	}
	points := parseFstab("# comment\nUUID=1 / ext4 defaults 0 1\n/dev/sdb1 /mnt/big\\040disk/ ext4 noauto 0 0\nswapfile none swap sw 0 0\n")
	if !reflect.DeepEqual(points, []string{"/", "/mnt/big disk"}) {
		t.Fatalf("%q", points)
	}
	if got := holding(append([]Mount{{Point: "/"}}, mounts...), "/media/tom/Stick/a"); got.Point != "/media/tom/Stick" {
		t.Fatalf("%+v", got)
	}
	if labelText(`Big\x20Disk`) != "Big Disk" {
		t.Fatal("label")
	}
}

func TestADiskIsKnownByWhatDiskutilSays(t *testing.T) {
	plist := func(fields string) []byte {
		return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>` + fields + `</dict></plist>`)
	}
	read := func(fields string) Volume {
		parsed, err := volumePlist(plist(fields))
		if err != nil {
			t.Fatal(err)
		}
		return volumeFrom(parsed, Mount{Point: "/Volumes/BIG", Type: "exfat"})
	}
	got := read(`<key>VolumeName</key><string>Big &amp; fast</string><key>VolumeUUID</key><string>AB12-CD</string>`)
	if got != (Volume{ID: "ab12-cd", Name: "Big & fast"}) {
		t.Fatalf("%+v", got)
	}
	got = read(`<key>TotalSize</key><integer>600000000</integer>`)
	if got != (Volume{ID: "exfat:BIG:600000000", Name: "BIG"}) {
		t.Fatalf("%+v", got)
	}
}
