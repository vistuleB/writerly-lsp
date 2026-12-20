#!/bin/sh
# macOS release builder. Xcode command-line tools and Zig are required.
set -eu
cd "$(dirname "$0")"
export CGO_ENABLED=1
go test -count=1 ./...
go vet ./...
mkdir -p dist
build(){
  name=writerly-lsp-$1-$2
  if [ "$1" = windows ]; then name=$name.exe; fi
  echo "Building $name"
  GOOS="$1" GOARCH="$2" CC="$3" go build -buildvcs=false -trimpath -ldflags="-s -w $4" -o "dist/$name" .
}
build darwin arm64 "clang -arch arm64" ""
build darwin amd64 "clang -arch x86_64" ""
build linux amd64 "zig cc -target x86_64-linux-musl" "-linkmode external -extldflags -static"
build linux arm64 "zig cc -target aarch64-linux-musl" "-linkmode external -extldflags -static"
build windows amd64 "zig cc -target x86_64-windows-gnu" ""
cd dist
./writerly-lsp-darwin-arm64 --version
stripper=${LLVM_STRIP:-/opt/homebrew/opt/llvm@21/bin/llvm-strip}
"$stripper" --strip-debug writerly-lsp-linux-* writerly-lsp-windows-*.exe
shasum -a 256 writerly-lsp-* > SHA256SUMS
file writerly-lsp-*
