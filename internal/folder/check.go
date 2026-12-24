package folder

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Refusal is why a folder may not be shared. The page writes the sentence from the code and its values.
type Refusal struct {
	Code    string `json:"code"`
	Path    string `json:"path,omitempty"`
	Example string `json:"example,omitempty"`
	Mount   string `json:"mount,omitempty"`
	Found   string `json:"found,omitempty"`
}

// Result describes a folder that may be shared.
type Result struct {
	Exists    bool   `json:"exists"`
	Disk      string `json:"disk"`
	FreeBytes uint64 `json:"freeBytes"`
	SizeBytes uint64 `json:"sizeBytes"`
	Volume    string `json:"volume"`
}

// Places of keys and passwords, in the home folder. A folder in one, or one that contains one, is not shared.
var keyPlaces = []string{
	".ssh", ".gnupg", ".aws", ".azure", ".kube", ".docker", ".config", ".netrc", ".git-credentials", ".npmrc", ".pypirc",
	".password-store", ".local/share/keyrings", ".mozilla", ".autobyteus", ".autobyteus-test", ".codex", ".claude",
	".claude.json", ".grok", ".gemini", "Library/Keychains", "Library/Application Support", "Library/Cookies",
	"Library/Containers", "Library/Group Containers",
}

type systemRules struct {
	folders []string // nothing in them is shared
	disks   []string // they hold disks, and are not shared themselves
}

var rules = map[string]systemRules{
	"darwin": {
		folders: []string{"/System", "/Library", "/private", "/usr", "/bin", "/sbin", "/etc", "/var", "/tmp", "/dev",
			"/Applications", "/cores", "/opt", "/Network"},
		disks: []string{"/Volumes"},
	},
	"linux": {
		folders: []string{"/etc", "/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32", "/proc", "/sys", "/dev",
			"/run", "/boot", "/var", "/tmp", "/root", "/snap", "/opt", "/lost+found"},
		disks: []string{"/mnt", "/media", "/run/media"},
	},
}

// Check says whether the folder a user named may be shared. It gives either a result or a refusal.
func (s *System) Check(input string) (Result, *Refusal, error) {
	given, ok := s.expand(input)
	if !ok {
		return Result{}, &Refusal{Code: "notFull"}, nil
	}
	resolved := resolve(given)
	if within(SharedLocation, given) || within(SharedLocation, resolved) {
		return Result{}, &Refusal{Code: "sharedLocation"}, nil
	}
	if resolved == "/" {
		return Result{}, &Refusal{Code: "systemDisk"}, nil
	}
	if refusal := s.keys(given, resolved); refusal != nil {
		return Result{}, refusal, nil
	}

	mounts, err := s.Mounts()
	if err != nil {
		return Result{}, nil, err
	}
	// Before anything else is said about the disk: nobody is told to choose a folder on a network drive and is then
	// refused again, and nothing below waits for a drive that does not answer.
	if s.onNetworkDrive(mounts, resolved) {
		return Result{}, &Refusal{Code: "networkDrive", Path: given}, nil
	}
	if expected := s.belongs(resolved); expected != "" && !mountedAt(mounts, expected) {
		return Result{}, &Refusal{Code: "noDisk", Mount: expected}, nil
	}
	if mountedAt(mounts, resolved) {
		return Result{}, &Refusal{Code: "wholeDisk", Path: given, Example: filepath.Join(given, "shared")}, nil
	}
	if s.systemFolder(given, resolved) {
		return Result{}, &Refusal{Code: "system", Path: given}, nil
	}

	exists := false
	target := existingAncestor(resolved)
	info, err := os.Stat(target)
	switch {
	case err == nil:
		exists = target == resolved
	case errors.Is(err, fs.ErrPermission):
	default:
		return Result{}, nil, err
	}
	notWritable := &Refusal{Code: "notWritable", Path: given}
	if err != nil || !info.IsDir() || syscall.Access(target, accessWrite|accessSearch) != nil {
		return Result{}, notWritable, nil
	}
	mount, err := s.MountOf(target)
	if err != nil {
		return Result{}, nil, err
	}
	if mount.ReadOnly {
		return Result{}, notWritable, nil
	}
	volume, err := s.Volume(mount)
	if err != nil {
		return Result{}, nil, err
	}
	free, total, err := s.Space(target)
	if err != nil {
		return Result{}, nil, err
	}
	return Result{Exists: exists, Disk: volume.Name, FreeBytes: free, SizeBytes: total, Volume: volume.ID}, nil, nil
}

const (
	accessWrite  = 2
	accessSearch = 1
)

// expand turns what was typed into a clean full path.
func (s *System) expand(input string) (string, bool) {
	if input == "~" || strings.HasPrefix(input, "~/") {
		input = s.Home + strings.TrimPrefix(input, "~")
	}
	if !filepath.IsAbs(input) || strings.ContainsRune(input, 0) {
		return "", false
	}
	return filepath.Clean(input), true
}

// keys refuses a folder that is in a place of keys, or that contains one. The path is judged as typed and with its
// links followed.
func (s *System) keys(given, resolved string) *Refusal {
	homes := []string{filepath.Clean(s.Home), resolve(s.Home)}
	paths := []string{given, resolved}
	for _, home := range homes {
		for _, name := range keyPlaces {
			for _, path := range paths {
				if within(s.fold(filepath.Join(home, name)), s.fold(path)) {
					return &Refusal{Code: "keys", Path: given}
				}
			}
		}
	}
	for _, home := range homes {
		for _, path := range paths {
			if found := s.keysInside(home, path); found != "" {
				return &Refusal{Code: "containsKeys", Path: given, Found: found}
			}
		}
	}
	return nil
}

// keysInside names a place of keys that the folder at path contains, relative to it.
func (s *System) keysInside(home, path string) string {
	below := func(place string) string {
		return strings.Join(strings.Split(place, "/")[len(strings.Split(path, "/")):], "/")
	}
	for _, name := range keyPlaces {
		place := filepath.Join(home, name)
		if !within(s.fold(path), s.fold(place)) {
			continue
		}
		if _, err := os.Lstat(place); err == nil {
			return below(place)
		}
	}
	// The home folder, and what holds it, is where keys are kept, whether or not any is there now.
	if within(s.fold(path), s.fold(home)) {
		return below(filepath.Join(home, keyPlaces[0]))
	}
	return ""
}

// fold compares paths as the Mac's usual file system does, where ~/.SSH is ~/.ssh.
func (s *System) fold(path string) string {
	if s.OS == "darwin" {
		return strings.ToLower(path)
	}
	return path
}

// The file systems of Linux whose files are on another computer. Having no source under /dev does not say it: ZFS has
// none and is a disk of this computer.
var networkTypes = map[string]bool{
	"nfs": true, "nfs4": true, "cifs": true, "smb3": true, "ceph": true, "davfs": true, "9p": true,
	"fuse.sshfs": true, "fuse.davfs": true, "fuse.rclone": true, "fuse.glusterfs": true,
}

// onNetworkDrive says whether the path, its links followed, is on a drive of another computer. The mount list alone says
// it, so the drive is not asked. Such a folder is not shared: its files would travel twice, the drive has nothing lasting
// to be known by, and each computer can use it directly.
func (s *System) onNetworkDrive(mounts []Mount, path string) bool {
	folded := make([]Mount, len(mounts))
	for i, mount := range mounts {
		mount.Point = s.fold(mount.Point)
		folded[i] = mount
	}
	mount := holding(folded, s.fold(path))
	if s.OS == "darwin" {
		return !mount.Local
	}
	return networkTypes[mount.Type]
}

func (s *System) systemFolder(given, resolved string) bool {
	rule := rules[s.OS]
	for _, path := range []string{given, resolved} {
		// Disks of a desktop session are mounted below /run.
		if s.OS == "linux" && strings.HasPrefix(path, "/run/media/") {
			if len(strings.Split(path, "/")) <= 4 {
				return true
			}
			continue
		}
		if s.OS == "linux" && strings.HasPrefix(path, "/media/") && len(strings.Split(path, "/")) <= 3 {
			return true
		}
		for _, folder := range rule.folders {
			// /etc, /tmp and /var are links into /private on a Mac; both names are covered.
			if within(s.fold(folder), s.fold(path)) {
				return true
			}
		}
		for _, disks := range rule.disks {
			if s.fold(path) == s.fold(disks) {
				return true
			}
		}
	}
	return false
}
