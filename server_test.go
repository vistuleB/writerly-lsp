package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestSites(t *testing.T) {
	x := newIndex()
	defer x.close()
	path := filepath.Join(t.TempDir(), "test.wly")
	text := "🙂 ##名#abc##<<value>>##two##<< >>á. \\>>skip \\\\>>yes\n!! >>inactive\n|> Section\n    !! handle=hidden\n    handle=foo <<value>>\n    title=>>bar\n\n    handle=text\n    ```js&title=>>ignore\n    x##<< >>not_a_link\n    ```"
	x.open(path, text, 1)
	d := x.files[path]
	got := []string{}
	for _, s := range d.sites {
		got = append(got, s.Kind+":"+s.Name)
		a, _, _ := locate(text, s.Span.Start)
		b, _, _ := locate(text, s.Span.End)
		if text[a:b] != s.Name {
			t.Fatal(s)
		}
	}
	if strings.Join(got, " ") != "def:名 def:two use:á use:yes comment:inactive def:foo use:bar def:x" {
		t.Fatal(got)
	}
}

func TestScopes(t *testing.T) {
	x := newIndex()
	defer x.close()
	root := t.TempDir()
	for file, src := range map[string]string{"a/book.wly": ">>x >>y >>z", "a/sub/part.wly": "x##<<", "a/#old/draft.wly": "x##<< y##<< >>x", "b/other.wly": "x##<< z##<<"} {
		p := filepath.Join(root, file)
		os.MkdirAll(filepath.Dir(p), 0755)
		if err := os.WriteFile(p, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	x.addRoot(root)
	d := x.files[filepath.Join(root, "a/book.wly")]
	got := x.diagnostics(d)
	if len(got) != 2 || got[0]["message"] != "Inaccessible handle: y" || got[1]["message"] != "Undefined handle: z" {
		t.Fatal(got)
	}
	def, _ := x.resolve(d, "x")
	refs := x.references(def, true)
	if len(refs) != 1 || refs[0].Path != d.path {
		t.Fatal(refs)
	}
	if _, err := x.rename(def, "y"); err == nil {
		t.Fatal("private shadow collision")
	}
}

func TestWire(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "a #.wly")
	os.WriteFile(target, []byte("|> Tag\n    handle=one"), 0644)
	doc := uri(filepath.Join(root, "b.wly"))
	var input, output bytes.Buffer
	client := server{out: &input}
	send := func(method string, id int, p Object) {
		msg := Object{"method": method, "params": p}
		if id > 0 {
			msg["id"] = id
		}
		client.send(msg)
	}
	send("initialize", 1, Object{"rootUri": uri(root)})
	send("initialized", 0, Object{})
	send("textDocument/didOpen", 0, Object{"textDocument": Object{"uri": doc, "version": 1, "text": "🐈 >>one\r\n>>"}})
	ask := func(method string, id int, pos Pos, name string) {
		send("textDocument/"+method, id, Object{"textDocument": Object{"uri": doc}, "position": pos, "newName": name})
	}
	ask("definition", 2, Pos{0, 6}, "")
	ask("references", 3, Pos{0, 6}, "")
	ask("completion", 4, Pos{1, 2}, "")
	ask("rename", 5, Pos{0, 6}, "two")
	ask("rename", 6, Pos{0, 6}, "bad name")
	send("textDocument/didChange", 0, Object{"textDocument": Object{"uri": doc, "version": 2}, "contentChanges": []Object{{"range": Range{Pos{0, 5}, Pos{0, 8}}, "text": "two"}}})
	ask("definition", 7, Pos{0, 6}, "")
	send("shutdown", 8, nil)
	send("exit", 0, nil)
	if err := serve(&input, &output); err != nil {
		t.Fatal(err)
	}
	in := bufio.NewReader(&output)
	results := map[int]string{}
	for in.Buffered() > 0 || output.Len() > 0 {
		b, err := readFrame(in)
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			ID     int
			Result json.RawMessage
			Error  json.RawMessage
			Params json.RawMessage
		}
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		results[m.ID] = string(m.Result) + string(m.Error) + string(m.Params)
	}
	for id, want := range map[int]string{0: "Undefined handle: two", 1: "utf-16", 2: uri(target), 3: doc, 4: "one", 5: "two", 6: "invalid Writerly handle", 7: "null", 8: "null"} {
		if !strings.Contains(results[id], want) {
			t.Fatalf("%d: %s wanted %s", id, results[id], want)
		}
	}
	if !strings.Contains(results[5], uri(target)) || !strings.Contains(results[5], doc) {
		t.Fatal(results[5])
	}
}

func TestIncremental(t *testing.T) {
	x := newIndex()
	defer x.close()
	path := filepath.Join(t.TempDir(), "doc.wly")
	x.open(path, "🙂 >>a\n>>a", 1)
	d := x.files[path]
	if err := x.edit(d, []Change{{&Range{Pos{0, 1}, Pos{0, 2}}, "x"}}, 2); err == nil {
		t.Fatal("accepted split surrogate")
	}
	if err := x.edit(d, []Change{{&Range{Pos{0, 2}, Pos{0, 2}}, "\n```\n"}, {&Range{Pos{3, 3}, Pos{3, 3}}, "\n```\n>>b"}}, 2); err != nil {
		t.Fatal(err)
	}
	fresh := Document{path: path}
	fresh.parse(x.parser, d.text)
	if !reflect.DeepEqual(fresh.sites, d.sites) || len(d.sites) != 1 || d.sites[0].Name != "b" {
		t.Fatal(d.sites)
	}
}

func TestCorpus(t *testing.T) {
	dir := "../writerly/conformance"
	manifest, err := os.ReadFile(dir + "/cases.tsv")
	if err != nil {
		t.Skip("no sibling conformance corpus")
	}
	x := newIndex()
	defer x.close()
	for _, row := range strings.Split(strings.TrimSpace(string(manifest)), "\n") {
		name, want, _ := strings.Cut(row, "\t")
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		d := Document{}
		d.parse(x.parser, string(src))
		if (len(d.problems) > 0) != (want == "invalid") {
			t.Error(name, d.problems)
		}
	}
}

func TestBook(t *testing.T) {
	book := os.Getenv("WRITERLY_TEST_CONTENT")
	if book == "" {
		t.Skip("set WRITERLY_TEST_CONTENT to a clean Writerly corpus")
	}
	root, err := filepath.Abs(book)
	if err != nil {
		t.Fatal(err)
	}
	x := newIndex()
	defer x.close()
	start := time.Now()
	x.addRoot(root)
	elapsed := time.Since(start)
	if len(x.files) == 0 {
		t.Fatal("empty book")
	}
	var all []string
	for path, d := range x.files {
		if len(d.problems) > 0 {
			t.Errorf("%s: %v", path, d.problems[0])
		}
		for _, s := range d.sites {
			all = append(all, fmt.Sprintf("%s\t%d\t%s\t%s", path[len(root)+1:], s.Span.Start.Line, s.Kind, s.Name))
		}
	}
	if out := os.Getenv("WRITERLY_TEST_SITES"); out != "" {
		sort.Strings(all)
		os.WriteFile(out, []byte(strings.Join(all, "\n")+"\n"), 0600)
	}
	t.Log(len(x.files), "files", len(all), "occurrences", elapsed)
}

func TestRefresh(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a.wly"), filepath.Join(root, "b.wly")
	if err := os.WriteFile(b, []byte("one##<<"), 0644); err != nil {
		t.Fatal(err)
	}
	x := newIndex()
	defer x.close()
	x.open(a, ">>one\n!! >>one", 1)
	def, state := x.resolve(x.files[a], "one")
	if state != "" || len(x.references(def, true)) != 2 {
		t.Fatal(state, def)
	}
	if err := os.WriteFile(b, []byte("other##<<"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := x.rename(def, "two"); err == nil {
		t.Fatal("stale edit")
	}
	x.open(b, "one##<< one##<<", 1)
	x.refresh(b)
	if len(x.diagnostics(x.files[b])) != 2 || x.diagnostics(x.files[a])[0]["message"] != "Ambiguous handle: one" {
		t.Fatal("unsaved duplicate")
	}
	x.files[b].closeTree()
	x.files[b].open = false
	x.refresh(b)
	x.scopes()
	if x.diagnostics(x.files[b])[0]["message"] != "Unused handle: other" || x.diagnostics(x.files[a])[0]["message"] != "Undefined handle: one" {
		t.Fatal("disk not restored")
	}
}

func TestPathRoundTrip(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "#old", "a % 🙂.wly")
	if pathOf(uri(path)) != path || !within(root, path) || within(root, root+"other") {
		t.Fatal(path, uri(path))
	}
	if pathOf("file://example.invalid/book.wly") != "" {
		t.Fatal("nonlocal URI")
	}
}
