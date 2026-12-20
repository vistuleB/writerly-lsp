package main

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	ts "github.com/tree-sitter/go-tree-sitter"

	"writerly-lsp/grammar"
)

type Pos struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type Range struct {
	Start Pos `json:"start"`
	End   Pos `json:"end"`
}

type Change struct {
	Range *Range
	Text  string
}

type Site struct {
	Path, Name, Kind string
	Span             Range
}

type Document struct {
	path, text, root, island string
	lines                    []string
	kinds                    []string
	tree                     *ts.Tree
	open                     bool
	version                  int
	sites                    []Site
	problems                 []Object
}

func parser() *ts.Parser {
	p := ts.NewParser()
	if err := p.SetLanguage(ts.NewLanguage(grammar.Language())); err != nil {
		panic(err)
	}
	return p
}

func units(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func span(row int, line string, start, end int) Range {
	col := units(line[:start])
	return Range{Pos{row, col}, Pos{row, col + units(line[start:end])}}
}

// LSP columns count UTF-16 code units, Tree-sitter columns count UTF-8 bytes.
func locate(text string, pos Pos) (int, ts.Point, bool) {
	start := 0
	for i := 0; i < pos.Line; i++ {
		n := strings.IndexByte(text[start:], '\n')
		if n < 0 {
			return 0, ts.Point{}, false
		}
		start += n + 1
	}
	offset := start
	for n := pos.Character; n > 0; {
		if offset == len(text) || text[offset] == '\r' || text[offset] == '\n' {
			return 0, ts.Point{}, false
		}
		r, size := utf8.DecodeRuneInString(text[offset:])
		n -= utf16.RuneLen(r)
		if n < 0 {
			return 0, ts.Point{}, false
		}
		offset += size
	}
	return offset, ts.NewPoint(uint(pos.Line), uint(offset-start)), pos.Line >= 0 && pos.Character >= 0
}

func (d *Document) closeTree() {
	if d.tree != nil {
		d.tree.Close()
		d.tree = nil
	}
}

func (d *Document) change(p *ts.Parser, changes []Change) error {
	text := d.text
	var edits []ts.InputEdit
	full := false
	for _, c := range changes {
		if c.Range == nil {
			text = c.Text
			full = true
			continue
		}
		a, start, ok := locate(text, c.Range.Start)
		b, end, good := locate(text, c.Range.End)
		if !ok || !good || a > b {
			return fmt.Errorf("invalid edit range")
		}
		next := start
		if i := strings.LastIndexByte(c.Text, '\n'); i >= 0 {
			next.Row += uint(strings.Count(c.Text, "\n"))
			next.Column = uint(len(c.Text) - i - 1)
		} else {
			next.Column += uint(len(c.Text))
		}
		edits = append(edits, ts.InputEdit{StartByte: uint(a), OldEndByte: uint(b), NewEndByte: uint(a + len(c.Text)), StartPosition: start, OldEndPosition: end, NewEndPosition: next})
		text = text[:a] + c.Text + text[b:]
	}
	if full {
		d.closeTree()
	} else if d.tree != nil {
		for i := range edits {
			d.tree.Edit(&edits[i])
		}
	}
	d.parse(p, text)
	return nil
}

func problem(r Range, severity int, msg string) Object {
	return Object{"range": r, "severity": severity, "source": "Writerly", "message": msg}
}

func (d *Document) parse(p *ts.Parser, text string) {
	tree := p.Parse([]byte(text), d.tree)
	d.closeTree()
	d.text = text
	d.lines = strings.Split(text, "\n")
	d.kinds = make([]string, len(d.lines))
	d.sites = nil
	d.problems = nil
	d.visit(tree.RootNode())
	for row, line := range d.lines {
		if strings.ContainsAny(line, ">#") || d.kinds[row] == "attribute" {
			d.scan(row, strings.TrimSuffix(line, "\r"))
		}
	}
	if d.open {
		d.tree = tree
	} else {
		tree.Close()
	}
}

var messages = map[string]string{
	"invalid_indentation": "Invalid indentation. Use four spaces per level and escape literal leading tabs.",
	"invalid_attribute":   "More than 100 padding characters in an attribute",
	"invalid_fence":       "Invalid code fence info or excessive annotation padding",
	"unclosed_fence":      "Unclosed code fence",
	"ERROR":               "Invalid Writerly syntax",
}

func (d *Document) visit(n *ts.Node) {
	row := int(n.StartPosition().Row)
	kind := n.Kind()
	msg := messages[kind]
	if n.IsMissing() {
		msg = "Missing " + kind
	}
	if msg != "" {
		line := strings.TrimSuffix(d.lines[row], "\r")
		a := min(len(line), int(n.StartPosition().Column))
		b := len(line)
		if int(n.EndPosition().Row) == row {
			b = min(b, int(n.EndPosition().Column))
		}
		d.problems = append(d.problems, problem(span(row, line, a, b), 1, msg))
		return
	}
	switch kind {
	case "text_line", "code_line", "attribute", "commented_attribute", "comment", "tag_marker", "opening_fence", "closing_fence", "blank_line":
		d.kinds[row] = kind
		if !n.HasError() {
			return
		}
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		d.visit(n.Child(i))
	}
}

const chars = `[\pL\pN\pM_.:'^-]`

var validName = regexp.MustCompile("^" + chars + `*[\pL\pN\pM_'^]$`)
var attr = regexp.MustCompile(`^ *handle=\s*([^\s#|]+)`)
var inline = regexp.MustCompile(`(?:^|[ {(\[]|##)(` + chars + `*[\pL\pN\pM_'^])(?:#[\pL\pN\pM_:'-]+)*##<<`)
var usage = regexp.MustCompile(`>>(` + chars + `+)`)

func escaped(s string, i int) bool {
	j := i
	for j > 0 && s[j-1] == '\\' {
		j--
	}
	return (i-j)%2 == 1
}

func (d *Document) scan(row int, line string) {
	add := func(a, b int, kind string) {
		d.sites = append(d.sites, Site{d.path, line[a:b], kind, span(row, line, a, b)})
	}
	kind := "use"
	switch d.kinds[row] {
	case "attribute":
		if m := attr.FindStringSubmatchIndex(line); m != nil {
			if validName.MatchString(line[m[2]:m[3]]) {
				add(m[2], m[3], "def")
			} else {
				d.problems = append(d.problems, problem(span(row, line, m[2], m[3]), 1, "Invalid handle name"))
			}
		}
	case "comment", "commented_attribute":
		kind = "comment"
	case "text_line", "code_line":
		// An explicit value consumes through the first unescaped same-line closer.
		if strings.Contains(line, "##<<") {
			afterValue := false
			for floor := 0; floor < len(line); {
				m := inline.FindStringSubmatchIndex(line[floor:])
				if m == nil {
					break
				}
				// Only an explicit closer allows a directly adjacent declaration.
				if floor > 0 && m[2] == 0 && !afterValue {
					floor += m[1]
					continue
				}
				afterValue = false
				add(floor+m[2], floor+m[3], "def")
				floor += m[1]
				for i := floor; i < len(line); {
					off := strings.Index(line[i:], ">>##")
					if off < 0 {
						break
					}
					i += off
					if !escaped(line, i) {
						floor = i + 4
						afterValue = true
						break
					}
					i += 4
				}
			}
		}
		if d.kinds[row] == "code_line" {
			return
		}
	default:
		return
	}
	for _, m := range usage.FindAllStringSubmatchIndex(line, -1) {
		if escaped(line, m[0]) {
			continue
		}
		name := strings.TrimRight(line[m[2]:m[3]], ".:-")
		if name != "" {
			add(m[2], m[2]+len(name), kind)
		}
	}
}
