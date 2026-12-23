# Testing

```sh
go vet ./...
gofmt -l cmd internal   # prints nothing
go test -race -count=1 ./...
```

The tests use real temporary folders, real sockets and a small NFS client of
their own (`internal/nfstest`). They mount nothing and need no administrator.
`nfstest.Disk` stands in for a disk that is pulled, swapped or of another file
system.

Test behaviour through a package's public functions or the protocol. A defect
found with a real file client gets a test here that fails without the fix.

## With real file clients

The tests' client is not the system's. A change to `nfs`, `share` or `door` is
also tried with the macOS and Linux file clients, **only in disposable virtual
machines, never by mounting on a computer someone works on**. Copies bigger than
a tenth of the machine's memory need the storage program and the mount on two
virtual machines: in one Linux kernel the client's unsent data holds up the
program's own disk writes, and the copy stands still for up to a minute or
fails. Mount with the options the extension uses, then check:

- ordinary work: many small files, `git`, a large file, rename, links, read-only
  files; the bytes on the storage side are the same;
- files the client has not looked at, and names it looked up and did not find,
  made meanwhile on the storage side: save over with a shorter text, append, open
  without truncating; and save over a file made read-only there, which must fail
  and leave it. Kernels send different calls for these, so try an old and a
  current Linux kernel and macOS;
- what `git` writes during a commit is flushed by the storage program (trace its
  `fsync` calls);
- a second mount with the used or a wrong token is refused;
- two connected computers on the same files, exclusive creates included;
- the stream lost for 3 s, lost for longer, and silent: calls end, and no write
  that was reported done is lost;
- the disk pulled, another disk in its place, and the disk put back, on APFS or
  ext4 and on exFAT;
- the storage program restarted with a file open.
