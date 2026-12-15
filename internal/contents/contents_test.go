package contents

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/index"
	"idxr/internal/search"
)

func md(path string, headings ...string) index.OutlineFile {
	f := index.OutlineFile{Path: path, Kind: "markdown", Status: index.StatusOK}
	line := 1
	for _, h := range headings {
		f.Sections = append(f.Sections, index.OutlineSection{Heading: h, FirstLine: line, LastLine: line + 3})
		line += 5
	}
	return f
}

func sample() []index.OutlineFile {
	return []index.OutlineFile{
		md("Zeta.md", "Zeta"),
		md("alpha.md"),
		md("notes/inbox.md", "Inbox"),
		{Path: "paper.pdf", Kind: "pdf", Status: index.StatusOK, Pages: 12},
		md("projects/alpha/plan.md", "", "Plan", "Plan / Pricing"),
		md("projects/alpha/Deploy.md", "Deploy"),
		md("projects/Beta/notes.md", "Beta / Release", "Beta / Release"),
		md("projects/readme.md", "Readme"),
		{Path: "scan.pdf", Kind: "pdf", Status: index.StatusNoText, Pages: 1},
		{Path: "big.md", Kind: "markdown", Status: index.StatusTooLarge},
		{Path: "locked.md", Kind: "markdown", Status: index.StatusUnreadable},
	}
}

func text(t *testing.T, tree *Tree, depth int) string {
	t.Helper()
	var b bytes.Buffer
	if err := tree.WriteText(&b, depth); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// corpus-contents 2.1: folders come from the paths, before files, each kind
// by name without case; sections keep file order; counts cover what is
// below.
func TestBuildAndText(t *testing.T) {
	tree := Build(sample())
	if tree.Files != 11 || tree.Sections != 9 {
		t.Fatalf("%d files, %d sections", tree.Files, tree.Sections)
	}
	want := `notes/  (1 file, 1 section)
  inbox.md  (1 section)
    Inbox  (lines 1-4)
projects/  (4 files, 7 sections)
  alpha/  (2 files, 4 sections)
    Deploy.md  (1 section)
      Deploy  (lines 1-4)
    plan.md  (3 sections)
      (no heading)  (lines 1-4)
      Plan  (lines 6-9)
      Plan / Pricing  (lines 11-14)
  Beta/  (1 file, 2 sections)
    notes.md  (2 sections)
      Beta / Release  (lines 1-4)
      Beta / Release  (lines 6-9)
  readme.md  (1 section)
    Readme  (lines 1-4)
alpha.md  (0 sections)
big.md  (too large)
locked.md  (unreadable)
paper.pdf  (12 pages)
scan.pdf  (no text)
Zeta.md  (1 section)
  Zeta  (lines 1-4)
`
	if got := text(t, tree, 0); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	// The order does not depend on the order of the outline.
	files := sample()
	for i, j := 0, len(files)-1; i < j; i, j = i+1, j-1 {
		files[i], files[j] = files[j], files[i]
	}
	if got := text(t, Build(files), 0); got != want {
		t.Fatalf("reversed input:\n%s", got)
	}
}

// --depth bounds the levels: 1 is the top entries.
func TestTextDepth(t *testing.T) {
	tree := Build(sample())
	want1 := "notes/  (1 file, 1 section)\nprojects/  (4 files, 7 sections)\nalpha.md  (0 sections)\nbig.md  (too large)\n" +
		"locked.md  (unreadable)\npaper.pdf  (12 pages)\nscan.pdf  (no text)\nZeta.md  (1 section)\n"
	if got := text(t, tree, 1); got != want1 {
		t.Fatalf("depth 1:\n%s", got)
	}
	got := text(t, tree, 2)
	for _, want := range []string{"  inbox.md  (1 section)\n", "  alpha/  (2 files, 4 sections)\n", "  Zeta  (lines 1-4)\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("depth 2 lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"    Inbox", "    plan.md", "Plan / Pricing"} {
		if strings.Contains(got, not) {
			t.Errorf("depth 2 holds %q:\n%s", not, got)
		}
	}
	full := text(t, tree, 0)
	for _, depth := range []int{-1, 5, 99, 1 << 40} {
		if text(t, tree, depth) != full {
			t.Errorf("depth %d is not the whole tree", depth)
		}
	}
	if got := text(t, Build(nil), 0); got != "" {
		t.Fatalf("an empty outline wrote %q", got)
	}
}

// The JSON nodes carry the agreed keys and no others, and every children
// list is a list.
func TestDocument(t *testing.T) {
	tree := Build(sample())
	raw, err := json.Marshal(map[string]any{"nodes": tree.Document()})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Nodes []map[string]any `json:"nodes"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	keys := func(m map[string]any) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sortStrings(out)
		return out
	}
	want := map[string][]string{
		"folder":  {"children", "files", "name", "path", "sections", "type"},
		"file":    {"children", "kind", "name", "pages", "path", "status", "type"},
		"section": {"file", "first_line", "heading", "last_line", "name", "page", "type"},
	}
	var files, sections int
	var walk func(nodes []map[string]any)
	walk = func(nodes []map[string]any) {
		for _, n := range nodes {
			typ, _ := n["type"].(string)
			if !reflect.DeepEqual(keys(n), want[typ]) {
				t.Errorf("%s node has keys %q", typ, keys(n))
			}
			switch typ {
			case "file":
				files++
			case "section":
				sections++
				continue
			}
			kids, ok := n["children"].([]any)
			if !ok {
				t.Errorf("children of %v is %T", n["path"], n["children"])
				continue
			}
			var next []map[string]any
			for _, k := range kids {
				next = append(next, k.(map[string]any))
			}
			walk(next)
		}
	}
	walk(doc.Nodes)
	if files != tree.Files || sections != tree.Sections {
		t.Fatalf("%d files and %d sections in the document", files, sections)
	}
	projects := doc.Nodes[1]
	if projects["name"] != "projects" || projects["path"] != "projects" || projects["files"] != 4.0 || projects["sections"] != 7.0 {
		t.Fatalf("projects %v", projects)
	}
	alpha := projects["children"].([]any)[0].(map[string]any)
	plan := alpha["children"].([]any)[1].(map[string]any)
	if alpha["path"] != "projects/alpha" || plan["path"] != "projects/alpha/plan.md" || plan["kind"] != "markdown" ||
		plan["status"] != "ok" || plan["pages"] != 0.0 {
		t.Fatalf("alpha %v\nplan %v", alpha, plan)
	}
	sec := plan["children"].([]any)[2].(map[string]any)
	if !reflect.DeepEqual(sec, map[string]any{"type": "section", "name": "Plan / Pricing", "file": "projects/alpha/plan.md",
		"heading": "Plan / Pricing", "first_line": 11.0, "last_line": 14.0, "page": 0.0}) {
		t.Fatalf("section %v", sec)
	}
	none := plan["children"].([]any)[0].(map[string]any)
	if none["name"] != NoHeading || none["heading"] != "" {
		t.Fatalf("section without a heading %v", none)
	}
	// An empty tree is an empty list, not null.
	if raw, _ := json.Marshal(Build(nil).Document()); string(raw) != "[]" {
		t.Fatalf("%s", raw)
	}
	if raw, _ := json.Marshal(Build([]index.OutlineFile{md("a.md")}).Document()); !strings.Contains(string(raw), `"children":[]`) {
		t.Fatalf("%s", raw)
	}
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// A name from the index cannot write to the terminal: the text form has no
// control character but its line breaks, and every node is one line.
func TestTextIsClean(t *testing.T) {
	files := []index.OutlineFile{
		md("evil\x1b[2J\x1b]0;title\x07/na\nme\r.md", "Head\x1b[31ming\nsecond line", "tab\there"),
		{Path: "bidi\u202egnp.md", Kind: "markdown", Status: "odd\x1b[0m\nstatus"},
	}
	tree := Build(files)
	got := text(t, tree, 0)
	if strings.ContainsAny(got, "\x1b\x07\r\u202e") {
		t.Fatalf("%q", got)
	}
	if n := strings.Count(got, "\n"); n != 5 {
		t.Fatalf("%d lines for 5 nodes:\n%q", n, got)
	}
	// The model itself keeps the stored values: a filter needs the path.
	if tree.Nodes[0].Path != "evil\x1b[2J\x1b]0;title\x07" || tree.Nodes[0].Children[0].Path != files[0].Path {
		t.Fatalf("%q", tree.Nodes[0].Path)
	}
}

// Paths the indexer never writes do not break the tree.
func TestOddPaths(t *testing.T) {
	tree := Build([]index.OutlineFile{md("a//b.md", "B"), md("/abs.md"), md("dir/"), md(""), md("a"), md("a/c.md")})
	if tree.Files != 6 || tree.Sections != 1 {
		t.Fatalf("%d files, %d sections", tree.Files, tree.Sections)
	}
	got := text(t, tree, 0)
	if strings.Count(got, "\n") != 6+4+1 {
		t.Fatalf("rows:\n%s", got)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestTextReportsAWriteError(t *testing.T) {
	if err := Build(sample()).WriteText(failingWriter{}, 0); err == nil {
		t.Fatal("no error")
	}
}

func find(t *testing.T, nodes []*Node, path string) *Node {
	t.Helper()
	for _, n := range nodes {
		if n.Path == path {
			return n
		}
		if n.Type == Folder && strings.HasPrefix(path, n.Path+"/") {
			return find(t, n.Children, path)
		}
	}
	t.Fatalf("no node %q", path)
	return nil
}

// corpus-contents 4.4: the scoped question of each kind of row, quoted and
// escaped so that it parses back to the filter of the row.
func TestQuestion(t *testing.T) {
	tree := Build([]index.OutlineFile{
		md("projects/alpha/plan.md"),
		md("notes/plan.md", "Pricing / Decision", "", "   "),
		md("My Notes/v1.2/it's a \"plan\".md", `The "big" one`, `back\slash`),
		md(`we\ird/x.md`),
		md("README"),
		{Path: "paper.pdf", Kind: "pdf", Status: index.StatusOK, Pages: 3},
	})
	plan := find(t, tree.Nodes, "notes/plan.md")
	odd := find(t, tree.Nodes, "My Notes/v1.2/it's a \"plan\".md")
	cases := []struct {
		node *Node
		want string
	}{
		{find(t, tree.Nodes, "projects/alpha"), `folder:projects/alpha what is in this folder?`},
		{plan, `file:"notes/plan.md" what does this say?`},
		{plan.Children[0], `file:"notes/plan.md" section:"Pricing / Decision" what does this say?`},
		{plan.Children[1], `file:"notes/plan.md" section:"" what does this say?`},
		{plan.Children[2], `file:"notes/plan.md" section:"   " what does this say?`},
		{find(t, tree.Nodes, "My Notes"), `folder:"My Notes" what is in this folder?`},
		{find(t, tree.Nodes, "My Notes/v1.2"), `folder:"My Notes/v1.2" what is in this folder?`},
		{odd, `file:"My Notes/v1.2/it's a \"plan\".md" what does this say?`},
		{odd.Children[0], `file:"My Notes/v1.2/it's a \"plan\".md" section:"The \"big\" one" what does this say?`},
		{odd.Children[1], `file:"My Notes/v1.2/it's a \"plan\".md" section:back\slash what does this say?`},
		{find(t, tree.Nodes, `we\ird`), `folder:we\ird what is in this folder?`},
		{find(t, tree.Nodes, `we\ird/x.md`), `file:"we\\ird/x.md" what does this say?`},
		{find(t, tree.Nodes, "README"), `file:README what does this say?`},
		{find(t, tree.Nodes, "paper.pdf"), `file:"paper.pdf" what does this say?`},
	}
	for _, c := range cases {
		got := c.node.Question()
		if got != c.want {
			t.Errorf("%s %q:\n got %s\nwant %s", c.node.Type, c.node.Name, got, c.want)
		}
		words, f, err := search.Parse(got)
		if err != nil {
			t.Errorf("%s does not parse: %v", got, err)
			continue
		}
		if !reflect.DeepEqual(f, c.node.Filter()) {
			t.Errorf("%s parsed to %+v, want %+v", got, f, c.node.Filter())
		}
		if words != FileWords && words != FolderWords {
			t.Errorf("%s left the words %q", got, words)
		}
	}
}

func TestCountsAndStatus(t *testing.T) {
	for status, want := range map[string]string{
		index.StatusOK: "ok", index.StatusNoText: "no text", index.StatusUnreadable: "unreadable",
		index.StatusTooLarge: "too large", "new\x1b[1m_status": "new␛[1m_status",
	} {
		if got := StatusText(status); got != want {
			t.Errorf("StatusText(%q) = %q, want %q", status, got, want)
		}
	}
	if got := StatusText(strings.Repeat("x", 500)); len(got) > 60 {
		t.Errorf("a long status is %d bytes", len(got))
	}
	for _, c := range []struct {
		n    Node
		want string
	}{
		{Node{Type: Section, FirstLine: 5, LastLine: 30}, "lines 5-30"},
		{Node{Type: Section, FirstLine: 5, LastLine: 5}, "line 5"},
		{Node{Type: Section, FirstLine: 5, LastLine: 2}, "line 5"},
		{Node{Type: Section}, ""},
		{Node{Type: Section, Page: 3}, "page 3"},
		{Node{Type: File, Kind: "pdf", Status: index.StatusOK, Pages: 1}, "1 page"},
		{Node{Type: Folder, Files: 1, Sections: 0}, "1 file, 0 sections"},
	} {
		if got := c.n.Count(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.n, got, c.want)
		}
	}
	ok := Node{Type: File, Status: index.StatusOK}
	if !ok.Readable() || (&Node{Type: File, Status: index.StatusNoText}).Readable() || (&Node{Type: Folder}).Readable() {
		t.Error("Readable")
	}
}
