# Design principles

- **One small program, standard library only.** It is downloaded onto users'
  computers and given their files; every dependency would be part of that trust.
- **The nodes carry, the program serves.** No network port another computer can
  reach, no TLS, no accounts, no discovery, no daemon and no stored settings.
  Settings arrive on the input; the program ends when the input closes.
- **One owner per package.**

  | Package | Owns |
  | --- | --- |
  | `cmd/autobyteus-file-server` | the commands, their input and output |
  | `internal/folder` | which folders may be shared, disks and their identity |
  | `internal/share` | the files of one shared folder: handles, numbers, open files, flushing, its state |
  | `internal/nfs` | the NFS and MOUNT protocol on the storage side |
  | `internal/door` | the connected side: the local port, held and resent calls |
  | `internal/xdr` | the wire format |

  `nfs` uses `share`; `share` uses `folder`; neither `share` nor `door` knows
  `nfs`. System differences are behind `folder.System`, so tests can stand in
  for a disk.
- **The user's files come first.**
  - Every path is resolved inside the folder (`os.Root`).
  - A create that names no size never empties a file that is there. One that
    names a size sets it, unless the file is read-only: then it is refused.
  - A create that names no size, for a file that is there and not empty, comes
    from a client that did not know the file. It is told once to look again, in
    the way its system understands; otherwise a shorter save would keep the end
    of another computer's text.
  - An exclusive create is truly exclusive; a name-changing call that comes
    twice gets its first answer.
  - A file number is never given to two files.
  - Another disk never takes the place of the shared one, and nothing is made
    where a disk is missing.
  - A call is answered when the system has the data; it is flushed to the disk
    within a second.
  - No lock is held during a disk operation of another file.
- **Fail, never hang.** A call that cannot be answered gets an I/O error after a
  bounded wait; the computer's other work goes on.
- **Say nothing private.** No file names, paths of the user's files, tokens or
  secrets in output or errors, apart from the answers the commands promise.
- **The extension pins a version.** A change of a command, its input or output is
  a change for the extension too.
