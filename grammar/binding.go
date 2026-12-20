package grammar

// #cgo CFLAGS: -std=c11 -I${SRCDIR}
// #include <tree_sitter/parser.h>
// const TSLanguage *tree_sitter_writerly(void);
import "C"
import "unsafe"

func Language() unsafe.Pointer { return unsafe.Pointer(C.tree_sitter_writerly()) }
