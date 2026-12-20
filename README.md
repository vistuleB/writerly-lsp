# Writerly language server

Go language server for [Writerly](https://github.com/vistuleB/writerly).
The [authoring conventions](CONVENTIONS.md) specify handle syntax, visibility and rename behavior.

## Installation

Choose the executable for your platform from [Releases](https://github.com/vistuleB/writerly-lsp/releases).
The names use `darwin` for macOS, `amd64` for Intel/AMD x86-64 and `arm64`
for Apple Silicon and other 64-bit ARM machines. Compare the binary's SHA-256
with `SHA256SUMS`. On Unix make it executable with `chmod +x`.
Run `writerly-lsp --version` to check the installation.

## Development

Build with Go 1.24 or later, cgo and a C compiler. Run from this directory.

```sh
go build -o bin/writerly-lsp .
go test -v ./...
go vet ./...
```

Configure an LSP client to run `bin/writerly-lsp` over stdin/stdout for local
`.wly` files. Open the project folder to index sibling documents. Each process
keeps its own index. Open buffers take precedence over disk snapshots. Clients
supporting watched files receive a registration for `**/*.wly`. On other clients,
reopen externally changed files or restart the server to refresh them.

Features include definitions, references, rename, completion after `>>`, semantic
tokens for handles, and open-document syntax and handle diagnostics. Commented
references participate in explicit navigation and renames but do not count as
active uses. A private `#` branch can shadow a parent definition. Renames return
workspace edits to the client. The server does not modify source files.

The server parses incremental UTF-16 edits with Tree-sitter and reindexes the
changed document. It retains syntax trees only for open files. The grammar
snapshot in `grammar/` is copied from the sibling `tree-sitter-writerly` by
`sh sync-grammar.sh` after generating the C sources there. Run tests again
after syncing. The shared corpus check uses the sibling `writerly` checkout.
Set `WRITERLY_TEST_CONTENT` to a clean directory of .wly files for the
optional book test. The vendored C grammar is [v0.1.0](https://github.com/vistuleB/tree-sitter-writerly/tree/v0.1.0).
Run `sh release.sh` on Apple Silicon with Go, Xcode command-line tools
and Zig to test and build the five distribution files and `SHA256SUMS`.

The current scope is local files (including drive-letter paths on Windows), handle operations and structural
syntax. Asset resolution, file moves and assembly-specific diagnostics remain
in the existing editor extensions.

The script uses Homebrew LLVM 21 for stripping debug data. Set `LLVM_STRIP`
to override its location. After verifying the artifacts, run
`python3 pin.py ../writerly-sublime ../writerly-vscode ../writerly-zed`
to copy the version and digests to the client checkouts before packaging.
