// Writerly's stdio language server. A single dispatcher owns the parser and
// index so edits are visible to every subsequent request in wire order.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const version = "0.1.0"

type file struct {
	URI     string
	Version int
	Text    string
}

type params struct {
	RootURI          string
	WorkspaceFolders []file
	TextDocument     file
	ContentChanges   []Change
	Changes          []file
	Position         Pos
	Context          struct{ IncludeDeclaration bool }
	NewName          string
	Capabilities     struct {
		Workspace struct {
			DidChangeWatchedFiles struct{ DynamicRegistration bool }
		}
	}
}

type request struct {
	ID     json.RawMessage
	Method string
	Params params
}

type server struct {
	*Index
	out      io.Writer
	shutdown bool
	watch    bool
	folders  []file
}

func (s *server) send(msg Object) {
	msg["jsonrpc"] = "2.0"
	b, err := json.Marshal(msg)
	if err != nil {
		panic(err)
	}
	fmt.Fprintf(s.out, "Content-Length: %d\r\n\r\n%s", len(b), b)
}

func (s *server) publish() {
	for _, d := range s.files {
		if d.open {
			s.send(Object{"method": "textDocument/publishDiagnostics", "params": Object{"uri": uri(d.path), "version": d.version, "diagnostics": s.diagnostics(d)}})
		}
	}
}

func tokens(d *Document) Object {
	sites := append([]Site{}, d.sites...)
	sort.Slice(sites, func(i, j int) bool {
		a, b := sites[i].Span.Start, sites[j].Span.Start
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Character < b.Character
	})
	last := Pos{}
	data := []int{}
	for _, site := range sites {
		if site.Kind == "comment" {
			continue
		}
		a := site.Span.Start
		if last.Line != a.Line {
			last.Character = 0
		}
		mod := 0
		if site.Kind == "def" {
			mod = 1
		}
		data = append(data, a.Line-last.Line, a.Character-last.Character, site.Span.End.Character-a.Character, 0, mod)
		last = a
	}
	return Object{"data": data}
}

func (s *server) handle(r request) {
	reply := func(result any) {
		if r.ID != nil {
			s.send(Object{"id": r.ID, "result": result})
		}
	}
	fail := func(code int, msg string) {
		if r.ID != nil {
			s.send(Object{"id": r.ID, "error": Object{"code": code, "message": msg}})
		} else {
			log.Print(msg)
		}
	}
	if s.shutdown {
		fail(-32600, "server shut down")
		return
	}
	p := r.Params
	path := pathOf(p.TextDocument.URI)
	d := s.files[path]
	switch r.Method {
	case "initialize":
		s.watch = p.Capabilities.Workspace.DidChangeWatchedFiles.DynamicRegistration
		s.folders = p.WorkspaceFolders
		if len(s.folders) == 0 {
			s.folders = []file{{URI: p.RootURI}}
		}
		reply(Object{"serverInfo": Object{"name": "writerly-lsp", "version": version}, "capabilities": Object{
			"positionEncoding": "utf-16", "textDocumentSync": 2, "definitionProvider": true, "referencesProvider": true,
			"renameProvider": Object{"prepareProvider": true}, "completionProvider": Object{"triggerCharacters": []string{">"}},
			"semanticTokensProvider": Object{"legend": Object{"tokenTypes": []string{"variable"}, "tokenModifiers": []string{"declaration"}}, "full": true},
		}})
	case "initialized":
		if s.watch {
			s.send(Object{"id": "watch-wly", "method": "client/registerCapability", "params": Object{"registrations": []Object{
				{"id": "writerly-files", "method": "workspace/didChangeWatchedFiles", "registerOptions": Object{"watchers": []Object{{"globPattern": "**/*.wly"}}}},
			}}})
		}
		for _, folder := range s.folders {
			root := pathOf(folder.URI)
			if info, err := os.Stat(root); err == nil && info.IsDir() {
				s.addRoot(root)
			}
		}
	case "shutdown":
		s.shutdown = true
		reply(nil)
	case "workspace/didChangeWatchedFiles":
		for _, c := range p.Changes {
			f := pathOf(c.URI)
			if filepath.Ext(f) != ".wly" {
				continue
			}
			for _, root := range s.roots {
				if within(root, f) {
					s.refresh(f)
					break
				}
			}
		}
		s.scopes()
		s.publish()
	case "textDocument/didOpen":
		if path == "" || filepath.Ext(path) != ".wly" {
			return
		}
		s.open(path, p.TextDocument.Text, p.TextDocument.Version)
		s.publish()
	case "textDocument/didClose":
		if d == nil {
			return
		}
		d.closeTree()
		d.open = false
		s.refresh(path)
		s.scopes()
		s.send(Object{"method": "textDocument/publishDiagnostics", "params": Object{"uri": uri(path), "diagnostics": []Object{}}})
		s.publish()
	case "textDocument/didChange":
		if d == nil || !d.open {
			return
		}
		if err := s.edit(d, p.ContentChanges, p.TextDocument.Version); err != nil {
			fail(-32602, err.Error())
			return
		}
		s.publish()
	case "textDocument/completion":
		if d == nil {
			reply(nil)
			return
		}
		reply(s.complete(d, p.Position))
	case "textDocument/semanticTokens/full":
		if d == nil {
			reply(nil)
			return
		}
		reply(tokens(d))
	case "textDocument/definition", "textDocument/references", "textDocument/prepareRename", "textDocument/rename":
		if d == nil {
			reply(nil)
			return
		}
		site, ok := d.at(p.Position)
		if !ok {
			reply(nil)
			return
		}
		def, state := s.resolve(d, site.Name)
		if state != "" {
			if r.Method == "textDocument/rename" {
				fail(-32602, state+" handle")
			} else {
				reply(nil)
			}
			return
		}
		switch r.Method {
		case "textDocument/definition":
			reply(location(def))
		case "textDocument/references":
			result := []Object{}
			if p.Context.IncludeDeclaration {
				result = append(result, location(def))
			}
			for _, ref := range s.references(def, true) {
				result = append(result, location(ref))
			}
			reply(result)
		case "textDocument/prepareRename":
			reply(Object{"range": site.Span, "placeholder": site.Name})
		case "textDocument/rename":
			edit, err := s.rename(def, p.NewName)
			if err != nil {
				fail(-32602, err.Error())
				return
			}
			reply(edit)
		}
	default:
		if r.ID != nil && r.Method != "" {
			fail(-32601, "unknown method "+r.Method)
		}
	}
}

func readFrame(in *bufio.Reader) ([]byte, error) {
	size := -1
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		k, v, _ := strings.Cut(line, ":")
		if strings.EqualFold(k, "Content-Length") {
			size, err = strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, err
			}
		}
	}
	if size < 0 || size > 64<<20 {
		return nil, fmt.Errorf("invalid frame length %d", size)
	}
	b := make([]byte, size)
	_, err := io.ReadFull(in, b)
	return b, err
}

func serve(in io.Reader, out io.Writer) error {
	s := server{Index: newIndex(), out: out}
	defer s.close()
	reader := bufio.NewReader(in)
	for {
		frame, err := readFrame(reader)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		var r request
		if err = json.Unmarshal(frame, &r); err != nil {
			log.Print(err)
			continue
		}
		if r.Method == "exit" {
			if !s.shutdown {
				return fmt.Errorf("exit without shutdown")
			}
			return nil
		}
		s.handle(r)
	}
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("writerly-lsp", version)
		return
	}
	if err := serve(os.Stdin, os.Stdout); err != nil {
		log.Fatal(err)
	}
}
