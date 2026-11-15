#!/usr/bin/env bash
# Builds the proxy version.dll into gotmod/build/.
set -euo pipefail
cd "$(dirname "$0")/.."
cc=$(nix build --no-link --print-out-paths nixpkgs#pkgsCross.mingwW64.buildPackages.gcc | grep -v -- -man)
mcf=$(nix build --no-link --print-out-paths nixpkgs#pkgsCross.mingwW64.windows.mcfgthreads)
mkdir -p build
# link everything statically: the DLL must not depend on mingw runtime DLLs
CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CC="$cc/bin/x86_64-w64-mingw32-gcc" \
	CGO_LDFLAGS="-static -L$mcf/lib" \
	go build -buildmode=c-shared -trimpath -ldflags=-s -o build/version.dll ./hook
rm -f build/version.h
