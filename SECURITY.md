# Security policy

## Supported versions

Security fixes go into the newest release.

## Verifying a release

Each release lists `SHA256SUMS` with the SHA-256 of every archive and of its
CycloneDX SBOM (`*.sbom.cdx.json`), which names the Go modules, the C
libraries (DuckDB, SQLite) and the web interface packages in it. Each archive
contains `THIRD_PARTY_NOTICES.txt`. The repository's Release workflow
(`.github/workflows/release.yml`) builds these files. It signs nothing: the
binaries are unsigned unless the notes of the release say otherwise. See
[Install and upgrade](README.md#install-and-upgrade) in the README for the
command that checks an archive.
