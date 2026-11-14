# Security policy

## Supported versions

Security fixes go into the newest release.

## Verifying a release

Each release lists `SHA256SUMS` with the SHA-256 of every archive and of its
CycloneDX SBOM (`*.sbom.cdx.json`), which names the Go modules, the C
libraries (DuckDB, SQLite) and the web interface packages in it. Each archive
contains `THIRD_PARTY_NOTICES.txt`. The repository's Release workflow
(`.github/workflows/release.yml`) builds these files; Nextron's release
process signs the binaries before the release is published. See
[Releases](README.md#releases) in the README.
