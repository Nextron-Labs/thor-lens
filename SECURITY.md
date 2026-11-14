# Security policy

## Reporting a vulnerability

Please report a vulnerability in THOR Lens privately, through GitHub's private
vulnerability reporting: open the repository's **Security** tab and choose
**Report a vulnerability**
(<https://github.com/Nextron-Labs/thor-lens/security/advisories/new>). Do not
open a public issue or pull request for it.

Include the THOR Lens version (`thorlens --version`), the operating system, and
the steps or input that show the problem. The report and the discussion stay
private until a fix is published.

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
