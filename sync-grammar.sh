#!/bin/sh
set -eu
cd "$(dirname "$0")"
src=../tree-sitter-writerly/src
cp "$src/parser.c" "$src/scanner.c" grammar/
cp "$src"/tree_sitter/*.h grammar/tree_sitter/
