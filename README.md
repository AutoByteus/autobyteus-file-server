# AutoByteus File Server

The file program of AutoByteus's **Shared File System** extension. One computer
(Mac or Linux) shares one chosen folder; the owner's other computers use it as a
folder of their own, at the same path, through their operating system's file
client (NFS version 3). Files stay on the sharing computer: nothing is synced or
copied.

The program is started by the extension, not by a person. It opens no network
port that another computer can reach and it does no encryption or sign-in of its
own: the AutoByteus nodes carry the bytes between computers over their own
encrypted, mutually checked connection.

## The two sides

- **Storage side** (`share`): serves one folder of this computer. Each
  connection on its private socket is one connected computer.
- **Connected side** (`door`): listens on `127.0.0.1` for this computer's own
  file client and passes each call to the current connection to the storage
  computer. While there is none, calls wait up to 5 seconds, then fail with an
  I/O error until there is one again. On macOS it repeats an answer about a file
  for 0.05 seconds, unless this computer has sent a change since.

## Commands

Each long-running command reads one JSON line from its input and ends when that
input closes.

| Command | Input and output |
| --- | --- |
| `check <folder>` | whether the folder may be shared, as one JSON object: `{exists, disk, freeBytes, sizeBytes, volume}` or `{refused: {code, path?, example?, mount?, found?}}` |
| `disks` | external disks as JSON: `[{name, path, freeBytes, sizeBytes}]` |
| `share --socket <s> [--make]` | input `{name, folder, volume, secret}`; a JSON line `{state, disk, mount, freeBytes, sizeBytes, volume}` at every change, `state` `ok`, `diskAway`, `notAllowed` or `folderGone`. A connection on `<s>` starts with `{uid, gid, token, system}` and a line end, then NFS records; `system` is the connected computer's, `darwin` or `linux` |
| `door --socket <s>` | input `{token}`; prints `{port}` once. A connection on `<s>` is a new stream and replaces the one before |
| `look <path>` | `{allowed}`: whether macOS lets this program open the folder |
| `version` | the version |

## What is shared, and what is not

One folder that the user chose. Refused: a whole disk, the system's folders,
folders with keys or credentials or that contain them (such as `~/.ssh`,
`~/.aws`, a home folder), a folder on a network drive, and the shared location
itself. Only the account that opened a connection, and root, may call; no path
or link leads out of the folder on the storage computer. A link is followed by
the computer that reads it.

## Limits

- File locks are local to each computer: two computers do not see each other's
  locks. Creating a file exclusively (as `git` does for its lock files) is
  exclusive for all.
- A save is on the shared disk within a second. If the storage computer loses
  power, or the disk is pulled out without ejecting it, saves of the last second
  can be lost. Before you pull out the disk, stop sharing and eject it.
- A program gets the current text when it opens a file. When two computers change
  the same file at the same time, the last save wins, as with two programs on one
  computer. The list of a folder can show another computer's change up to about
  3 seconds late.
- Letter case follows the shared disk. On a Mac's usual disk `Readme.txt` and
  `README.txt` are one file, also when a Linux computer makes them: the second
  save replaces the first.
- A current Linux (seen on 7.0) checks no permission when it appends to a file it
  has not looked at, so an append to a file made read-only goes through. Saving
  over such a file is refused.
- Disks without modes or links (exFAT, FAT) have none here either. Their files
  have no lasting numbers: after the program restarts, an open file that was
  renamed before and not looked up since gives a "stale file handle" error.
- Tested with the file clients of macOS 26 and Ubuntu 24.04.

## Licence

AGPL-3.0-only or commercial; see [LICENSING.md](LICENSING.md) and
[THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES). Releases up to v0.2.1 are the
earlier, separate NFS setup tool, which this repository no longer contains.
[EXTRACTION.md](EXTRACTION.md) records where the repository came from.
