# Release

A release is published **only on the founder's word**.

- Versions are `vx.y.z`. v0.2.1 and earlier are the previous NFS tool; their
  releases stay as they are.
- Run the **Release** workflow on the reviewed commit with the version. Without
  `publish` it is a test build: signed, notarized and uploaded as the run's
  artifacts. With `publish` it also tags and creates the GitHub Release with the
  four archives and `SHA256SUMS`.
- Signing needs the repository secrets `NFS_MAC_CERTIFICATE_P12_BASE64`,
  `NFS_MAC_CERTIFICATE_PASSWORD`, `NFS_MAC_SIGNING_IDENTITY`, `APPLE_ID`,
  `APPLE_APP_SPECIFIC_PASSWORD` and `APPLE_TEAM_ID`.
- After publishing, download each archive, compare it with `SHA256SUMS`, and
  check the macOS programs: `codesign --verify --strict --check-notarization
  -R="notarized" <program>`.
- The Shared File System extension pins the version and each archive's hash, so
  the program is released before the extension that pins it. A published release
  is never replaced; a fix is a new version.
