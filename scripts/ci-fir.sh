#!/usr/bin/env bash
# ci-fir.sh <dir> — download the fir release at the dist.lock floor into
# <dir>/fir for the e2e tests, and check its sha256. Needs gh with a token.
set -euo pipefail
dir=${1:?usage: ci-fir.sh <dir>}
cd "$(dirname "$0")/.."
v=$(jq -r .fir dist.lock | tr -d '>=')
mkdir -p "$dir"
gh release download "v$v" --repo kfet/fir --dir "$dir" --clobber \
	-p fir-linux-amd64 -p checksums.txt
(cd "$dir" && grep -E ' \*?fir-linux-amd64$' checksums.txt | sha256sum -c -)
mv "$dir/fir-linux-amd64" "$dir/fir"
chmod +x "$dir/fir"
"$dir/fir" --version
