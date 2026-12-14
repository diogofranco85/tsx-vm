package compiler

import (
	"strings"
	"sync"
)

// Source files are interned to small integers so that every Pos and Token
// can say which file it belongs to: a linked program is one AST made of many
// files, and a diagnostic or a stack frame must name the right one. Id 0 is
// "unknown" (a synthesized node). Like the type tables, the registry is
// shared by every compilation in the process and only grows.
var files = struct {
	sync.Mutex
	names []string
	ids   map[string]int
}{names: []string{""}, ids: map[string]int{"": 0}}

func fileID(name string) int {
	files.Lock()
	defer files.Unlock()
	if id, ok := files.ids[name]; ok {
		return id
	}
	files.names = append(files.names, name)
	files.ids[name] = len(files.names) - 1
	return len(files.names) - 1
}

func fileName(id int) string {
	files.Lock()
	defer files.Unlock()
	return files.names[id]
}

// Standard-library sources have names no user file can have: a prelude chunk
// compiled into every program that mentions what it declares is
// "<prelude:name>", and a library module is "@std/name.tsv". Code from a
// prelude chunk has no file in the bytecode (its frames print `line n`, as
// before); a library module has one like any module.
func isPrelude(name string) bool { return strings.HasPrefix(name, "<prelude:") }

func isStdFile(name string) bool { return isPrelude(name) || strings.HasPrefix(name, "@std/") }

// userName makes sure the name of a user file can never pass for a standard
// one (a local "@std/x.tsv" or a file called "<prelude:x>"): such names get a
// "./" prefix. Std-ness is decided by where a source was loaded from, and the
// name checks above then cannot be spoofed.
func userName(name string) string {
	if isStdFile(name) {
		return "./" + name
	}
	return name
}
