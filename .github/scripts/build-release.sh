#!/usr/bin/env bash
# Builds a THOR Lens release for this machine's OS and architecture, as the
# release workflow does on each runner: the web UI from a clean `npm ci`, both
# binaries with cgo and the Go toolchain that go.mod names, the third-party
# notices (in the archive, and served by the binary at /THIRD_PARTY_NOTICES.txt),
# the smoke test that proves the real web UI is embedded, the archive, its
# CycloneDX SBOM and SHA256SUMS. Nothing is signed here: Nextron signs
# releases outside this repository.
#
# Environment:
#   THORLENS_VERSION     version to build, such as 0.11.0 for the tag v0.11.0
#                        (default: the release line and the commit, 0.11-4f3d2e6)
#   RELEASE_OUT_DIR      where the archive, SBOM and SHA256SUMS go (default: dist)
#   THORLENS_SMOKE_PORT  port for the smoke test's server (default: 18080)

set -euo pipefail

# The SBOM generator, pinned so that every release uses the same one.
cyclonedx_gomod=github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@v1.12.0

repository_root="$(git rev-parse --show-toplevel)"
cd "${repository_root}"

# Use the toolchain that go.mod pins even where a newer Go is installed;
# actions/setup-go installs exactly that one.
toolchain="$(sed -n 's/^toolchain //p' go.mod)"
if [[ -n "${toolchain}" ]]; then
  export GOTOOLCHAIN="${toolchain}"
fi
export CGO_ENABLED=1

release_line="$(cat internal/version/VERSION)"
version="${THORLENS_VERSION:-${release_line}-$(git rev-parse --short HEAD)}"
case "${version}" in
  "${release_line}" | "${release_line}".* | "${release_line}"-*) ;;
  *)
    echo "::error::Version ${version} is not on the release line ${release_line} of internal/version/VERSION" >&2
    exit 1
    ;;
esac
export THORLENS_VERSION="${version}"

goos="$(go env GOOS)"
goarch="$(go env GOARCH)"
exe=""
if [[ "${goos}" == windows ]]; then
  exe=".exe"
fi
# A cgo binary otherwise needs the build machine's macOS version. 12 is the
# oldest that Go supports; the flags also key Go's build cache.
if [[ "${goos}" == darwin ]]; then
  export MACOSX_DEPLOYMENT_TARGET=12.0
  export CGO_CFLAGS="${CGO_CFLAGS:--O2 -g} -mmacosx-version-min=${MACOSX_DEPLOYMENT_TARGET}"
  export CGO_LDFLAGS="${CGO_LDFLAGS:--O2 -g} -mmacosx-version-min=${MACOSX_DEPLOYMENT_TARGET}"
fi
name="thorlens_${version}_${goos}_${goarch}"
out_dir="${RELEASE_OUT_DIR:-${repository_root}/dist}"
stage="${out_dir}/${name}"
work="$(mktemp -d)"
trap 'rm -rf -- "${work}"' EXIT

rm -rf -- "${stage}" "${out_dir}/${name}".* "${out_dir}/SHA256SUMS"
mkdir -p "${stage}"
echo "Building THOR Lens ${version} for ${goos}/${goarch} with $(go env GOVERSION)"

(cd web && npm ci --no-audit --no-fund && npm run build)

node .github/scripts/third-party.mjs --notices "${stage}/THIRD_PARTY_NOTICES.txt" --version "${version}"
cp "${stage}/THIRD_PARTY_NOTICES.txt" internal/server/static/dist/

ldflags="-X github.com/NextronSystems/thor-lens/internal/version.Version=${version}"
go build -trimpath -ldflags "${ldflags}" -o "${stage}/thorlens${exe}" ./cmd/thorlens
go build -trimpath -ldflags "${ldflags}" -o "${stage}/thorlens-agents${exe}" ./cmd/thorlens-agents
cp LICENSE README.md "${stage}/"
cp -R scenarios "${stage}/scenarios"
if [[ "${goos}" == linux ]] && command -v objdump >/dev/null; then
  echo "thorlens needs glibc $(objdump -T "${stage}/thorlens" | grep -o 'GLIBC_[0-9.]*' | sort -uV | tail -n 1)"
fi

THORLENS_BIN_DIR="${stage}" THORLENS_SMOKE_NOTICES=1 ./.github/scripts/smoke-test.sh

# cyclonedx-gomod reads the Go modules from each binary; third-party.mjs adds
# their licences, the C libraries and the web interface's packages.
for binary in thorlens thorlens-agents; do
  go run "${cyclonedx_gomod}" bin -json -std -version "v${version}" \
    -output "${work}/${binary}.cdx.json" "${stage}/${binary}${exe}"
done
node .github/scripts/third-party.mjs --sbom "${out_dir}/${name}.sbom.cdx.json" --version "${version}" \
  --go-sbom "${work}/thorlens.cdx.json" --go-sbom "${work}/thorlens-agents.cdx.json"

cd "${out_dir}"
if [[ "${goos}" == windows ]]; then
  archive="${name}.zip"
  7z a -tzip -bd -bso0 "${archive}" "${name}"
else
  archive="${name}.tar.gz"
  tar -czf "${archive}" "${name}"
fi
if command -v sha256sum >/dev/null; then
  sha256sum "${archive}" "${name}.sbom.cdx.json" >SHA256SUMS
else
  shasum -a 256 "${archive}" "${name}.sbom.cdx.json" >SHA256SUMS
fi
echo "Release files in ${out_dir}:"
cat SHA256SUMS
