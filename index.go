package main

import (
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode/utf8"

	ts "github.com/tree-sitter/go-tree-sitter"
)

type Object map[string]any
type Index struct {
	parser  *ts.Parser
	files   map[string]*Document
	roots   []string
	symbols map[string]map[string][]Site // name -> path -> occurrences
}

func newIndex() *Index {
	return &Index{parser: parser(), files: map[string]*Document{}, symbols: map[string]map[string][]Site{}}
}

func (x *Index) close() {
	for _, d := range x.files {
		d.closeTree()
	}
	x.parser.Close()
}

func pathOf(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Host != "" && u.Host != "localhost" || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	path := u.Path
	if runtime.GOOS == "windows" {
		if len(path) < 4 || path[0] != '/' || path[2] != ':' || path[3] != '/' {
			return ""
		}
		path = strings.ToUpper(path[1:2]) + path[2:]
	}
	if !filepath.IsAbs(path) {
		return ""
	}
	return filepath.Clean(path)
}

func uri(path string) string {
	path = filepath.ToSlash(path)
	if runtime.GOOS == "windows" {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func within(dir, path string) bool {
	return dir == path || strings.HasPrefix(path, dir+string(filepath.Separator))
}

func (x *Index) unindex(sites []Site) {
	for _, s := range sites {
		byFile := x.symbols[s.Name]
		delete(byFile, s.Path)
		if len(byFile) == 0 {
			delete(x.symbols, s.Name)
		}
	}
}

func (x *Index) index(d *Document) {
	for _, s := range d.sites {
		if x.symbols[s.Name] == nil {
			x.symbols[s.Name] = map[string][]Site{}
		}
		group := x.symbols[s.Name]
		group[d.path] = append(group[d.path], s)
	}
	x.files[d.path] = d
}

func (x *Index) refresh(path string) {
	old := x.files[path]
	if old != nil && old.open {
		return
	}
	if old != nil {
		x.unindex(old.sites)
		delete(x.files, path)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil || !utf8.Valid(data) {
		return
	}
	d := &Document{path: path}
	d.parse(x.parser, strings.TrimPrefix(string(data), "\uFEFF"))
	x.index(d)
}

func (x *Index) addRoot(dir string) {
	home, _ := os.UserHomeDir()
	if dir == "" || dir == filepath.Dir(dir) || dir == home || dir == "/tmp" || dir == "/private/tmp" {
		return
	}
	for _, root := range x.roots {
		if within(root, dir) {
			return
		}
	}
	x.roots = append(x.roots, dir)
	filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if e.IsDir() {
			switch e.Name() {
			case "node_modules", "build", "dist", "out", "target", "__pycache__":
				return fs.SkipDir
			}
			if path != dir && strings.HasPrefix(e.Name(), ".") {
				return fs.SkipDir
			}
		} else if strings.HasSuffix(path, ".wly") {
			x.refresh(path)
		}
		return nil
	})
	x.scopes()
}

func (x *Index) scopes() {
	containers := map[string]bool{}
	for path := range x.files {
		containers[filepath.Dir(path)] = true
	}
	for path, d := range x.files {
		d.root = filepath.Dir(path)
		for p := d.root; p != filepath.Dir(p); p = filepath.Dir(p) {
			if containers[p] {
				d.root = p
			}
		}
		d.island = ""
		for p := path; p != d.root; p = filepath.Dir(p) {
			if strings.HasPrefix(filepath.Base(p), "#") {
				d.island = p
				break
			}
		}
	}
}

func (x *Index) open(path, text string, version int) {
	if x.files[path] == nil {
		dir := filepath.Dir(path)
		for p := dir; p != filepath.Dir(p); p = filepath.Dir(p) {
			if _, err := os.Stat(filepath.Join(p, "__parent.wly")); err == nil {
				dir = p
			}
			if _, err := os.Stat(filepath.Join(p, ".git")); err == nil {
				break
			}
		}
		x.addRoot(dir)
	}
	if old := x.files[path]; old != nil {
		x.unindex(old.sites)
		old.closeTree()
	}
	d := &Document{path: path, open: true, version: version}
	d.parse(x.parser, text)
	x.index(d)
	x.scopes()
}

func (x *Index) edit(d *Document, changes []Change, version int) error {
	if version <= d.version {
		return fmt.Errorf("out-of-order document version")
	}
	old := d.sites
	if err := d.change(x.parser, changes); err != nil {
		return err
	}
	x.unindex(old)
	x.index(d)
	d.version = version
	return nil
}

// Prefer the deepest visible private branch. Never select a duplicate arbitrarily.
func (x *Index) resolve(d *Document, name string) (Site, string) {
	var best Site
	state := "Undefined"
	depth := -1
	for path, sites := range x.symbols[name] {
		other := x.files[path]
		if other.root != d.root {
			continue
		}
		for _, s := range sites {
			if s.Kind != "def" {
				continue
			}
			if other.island != "" && !within(other.island, d.path) {
				if depth < 0 {
					state = "Inaccessible"
				}
				continue
			}
			n := len(other.island)
			if n > depth {
				depth = n
				best = s
				state = ""
			} else if n == depth {
				state = "Ambiguous"
			}
		}
	}
	return best, state
}

func (x *Index) references(def Site, comments bool) []Site {
	var result []Site
	for path, sites := range x.symbols[def.Name] {
		target, state := x.resolve(x.files[path], def.Name)
		if state != "" || target != def {
			continue
		}
		for _, s := range sites {
			if s.Kind == "use" || comments && s.Kind == "comment" {
				result = append(result, s)
			}
		}
	}
	sort.Slice(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Span.Start.Line != b.Span.Start.Line {
			return a.Span.Start.Line < b.Span.Start.Line
		}
		return a.Span.Start.Character < b.Span.Start.Character
	})
	return result
}

func (x *Index) diagnostics(d *Document) []Object {
	out := append([]Object{}, d.problems...)
	for _, s := range d.sites {
		if s.Kind == "comment" {
			continue
		}
		_, state := x.resolve(d, s.Name)
		if s.Kind == "def" {
			if state == "Ambiguous" {
				state = "Duplicate"
			} else if len(x.references(s, false)) == 0 {
				out = append(out, problem(s.Span, 2, "Unused handle: "+s.Name))
			}
		}
		if state != "" {
			out = append(out, problem(s.Span, 1, state+" handle: "+s.Name))
		}
	}
	return out
}

func (d *Document) at(pos Pos) (Site, bool) {
	for _, s := range d.sites {
		start := s.Span.Start.Character
		if s.Kind != "def" {
			start -= 2
		}
		if s.Span.Start.Line == pos.Line && pos.Character >= start && pos.Character <= s.Span.End.Character {
			return s, true
		}
	}
	return Site{}, false
}

func (x *Index) complete(d *Document, pos Pos) []Object {
	items := []Object{}
	if pos.Line < 0 || pos.Line >= len(d.lines) {
		return items
	}
	switch d.kinds[pos.Line] {
	case "text_line", "attribute":
	default:
		return items
	}
	line := d.lines[pos.Line]
	end, _, ok := locate(line, Pos{0, pos.Character})
	if !ok {
		return items
	}
	i := strings.LastIndex(line[:end], ">>")
	if i < 0 || escaped(line, i) {
		return items
	}
	prefix := line[i+2 : end]
	var names []string
	for name := range x.symbols {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if _, state := x.resolve(d, name); state == "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		items = append(items, Object{"label": name, "kind": 18, "textEdit": Object{"range": span(pos.Line, line, i+2, end), "newText": name}})
	}
	return items
}

func location(s Site) Object { return Object{"uri": uri(s.Path), "range": s.Span} }

func (x *Index) rename(def Site, name string) (Object, error) {
	if !validName.MatchString(name) {
		return nil, fmt.Errorf("invalid Writerly handle")
	}
	changes := map[string][]Object{}
	if name != def.Name {
		origin := x.files[def.Path]
		for path := range x.symbols[name] {
			d := x.files[path]
			if d.root != origin.root {
				continue
			}
			if origin.island != "" && !within(origin.island, path) {
				continue
			}
			target, state := x.resolve(d, name)
			if state != "" || len(x.files[target.Path].island) <= len(origin.island) {
				return nil, fmt.Errorf("rename would collide with existing handle or reference %q", name)
			}
		}
		for _, s := range append(x.references(def, true), def) {
			if target, state := x.resolve(x.files[s.Path], name); state == "" && len(x.files[target.Path].island) >= len(origin.island) {
				return nil, fmt.Errorf("new name shadowed at %s", s.Path)
			}
			key := uri(s.Path)
			// A client may not support file watching. Never offer stale offsets
			// for a closed file that changed since we read it.
			if doc := x.files[s.Path]; !doc.open && changes[key] == nil {
				data, err := os.ReadFile(s.Path)
				if err != nil || strings.TrimPrefix(string(data), "\uFEFF") != doc.text {
					return nil, fmt.Errorf("file changed on disk, reopen before renaming: %s", s.Path)
				}
			}
			changes[key] = append(changes[key], Object{"range": s.Span, "newText": name})
		}
	}
	return Object{"changes": changes}, nil
}
