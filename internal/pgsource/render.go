package pgsource

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The header lines of an object file, after the title.
const (
	kindPrefix     = "Kind: "
	schemaPrefix   = "Schema: "
	databasePrefix = "Database: "
	objectPrefix   = "Object: "
)

// errNoDefinition says the catalog gave no definition for an object that
// has one, which happens when the object is dropped while it is read.
var errNoDefinition = errors.New("the catalog returned no definition for it; it may have been dropped during the read")

// objects turns a snapshot into the objects of a sync, named and ordered.
func objects(snap *Snapshot) []*object {
	var out []*object
	for i := range snap.Relations {
		r := &snap.Relations[i]
		kind := relationKind(r.Kind)
		if kind == "" {
			continue // a kind this build does not copy
		}
		o := &object{
			identity: kind + " " + qualified(r.Schema, r.Name), kind: kind,
			schema: cleanName(r.Schema), name: cleanName(r.Name), oid: r.OID, rawSchema: r.Schema,
			sampled: r.Sample != nil, sampleError: oneLine(r.SampleError, maxErrorRunes),
		}
		o.render = func(database, identity string) ([]byte, error) { return renderRelation(r, kind, database, identity) }
		out = append(out, o)
	}
	for i := range snap.Functions {
		f := &snap.Functions[i]
		kind := kindFunction
		if f.Procedure {
			kind = kindProcedure
		}
		args := oneLine(f.ArgTypes, maxTypeRunes)
		o := &object{
			identity: kind + " " + qualified(f.Schema, f.Name) + "(" + args + ")", kind: kind,
			schema: cleanName(f.Schema), name: cleanName(f.Name), oid: f.OID, rawSchema: f.Schema, argTypes: args,
		}
		o.render = func(database, identity string) ([]byte, error) { return renderFunction(f, kind, database, identity) }
		out = append(out, o)
	}
	for i := range snap.Types {
		t := &snap.Types[i]
		o := &object{
			identity: kindType + " " + qualified(t.Schema, t.Name), kind: kindType,
			schema: cleanName(t.Schema), name: cleanName(t.Name), oid: t.OID, rawSchema: t.Schema,
		}
		o.render = func(database, identity string) ([]byte, error) { return renderType(t, database, identity) }
		out = append(out, o)
	}
	for i := range snap.Extensions {
		e := &snap.Extensions[i]
		o := &object{
			identity: kindExtension + " " + cleanName(e.Name), kind: kindExtension,
			schema: cleanName(e.Schema), name: cleanName(e.Name), oid: e.OID,
		}
		o.render = func(database, identity string) ([]byte, error) { return renderExtension(e, database, identity) }
		out = append(out, o)
	}
	assignNames(out)
	return out
}

func relationKind(relkind string) string {
	switch relkind {
	case RelTable:
		return kindTable
	case RelPartitioned:
		return kindPartitioned
	case RelView:
		return kindView
	case RelMatView:
		return kindMatView
	}
	return ""
}

// page builds one object file.
type page struct{ b strings.Builder }

// header writes the title and the four lines that name the object. Every
// value is one clean, escaped line, so none can start another header line
// or a link. The file holds no time, which would rewrite an unchanged
// object.
func (p *page) header(name, kind, schema, database, identity string) {
	p.b.WriteString("# " + escape(cleanName(name)) + "\n\n")
	p.b.WriteString(kindPrefix + kind + "\n")
	p.b.WriteString(schemaPrefix + escape(cleanName(schema)) + "\n")
	p.b.WriteString(databasePrefix + escape(cleanName(database)) + "\n")
	p.b.WriteString(objectPrefix + escape(identity) + "\n")
}

// para writes a paragraph of escaped prose.
func (p *page) para(text string) {
	if text != "" {
		p.b.WriteString("\n" + escapeLine(text) + "\n")
	}
}

// field writes "Label: value" as a paragraph of its own.
func (p *page) field(label, value string) {
	if value != "" {
		p.b.WriteString("\n" + label + ": " + escape(value) + "\n")
	}
}

func (p *page) heading(text string) { p.b.WriteString("\n## " + escape(text) + "\n") }

// block writes text in a fenced block. The fence is longer than any run of
// backticks in the text, so the text cannot end the block.
func (p *page) block(text string) {
	text = cleanBlock(text)
	f := fence(text)
	p.b.WriteString("\n" + f + "sql\n" + text + "\n" + f + "\n")
}

// table writes a table. Every cell is one escaped line; an empty cell is
// left empty.
func (p *page) table(head []string, rows [][]string) {
	line := func(cells []string) {
		p.b.WriteString("|")
		for _, c := range cells {
			p.b.WriteString(" " + c + " |")
		}
		p.b.WriteString("\n")
	}
	p.b.WriteString("\n")
	line(head)
	rule := make([]string, len(head))
	for i := range rule {
		rule[i] = "---"
	}
	line(rule)
	for _, r := range rows {
		line(r)
	}
}

// bytes is the finished file, or an error for one that is too large to be
// written and read back.
func (p *page) bytes() ([]byte, error) {
	if p.b.Len() > maxFileBytes {
		return nil, fmt.Errorf("its description is %d bytes, over the limit of %d", p.b.Len(), maxFileBytes)
	}
	return []byte(p.b.String()), nil
}

// definition writes a definition that the server may have cut and that is
// cut here to limit bytes. original is the size the server measured, or 0.
func (p *page) definition(text string, original int64, limit int) {
	text = strings.ToValidUTF8(text, "�")
	if original < int64(len(text)) {
		original = int64(len(text))
	}
	shown, cut := cutBytes(text, limit)
	p.block(shown)
	if cut || original > int64(len(shown)) {
		p.b.WriteString(fmt.Sprintf("\nThe definition was cut at %d bytes; the original is %d bytes.\n", len(shown), original))
	}
}

// cell is a table cell: one clean, escaped line.
func cell(text string, max int) string { return escape(oneLine(text, max)) }

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

// columnRows are the rows of a column table.
func columnRows(cols []Column) [][]string {
	rows := make([][]string, 0, len(cols))
	for _, c := range cols {
		def := oneLine(c.Default, maxDefaultRunes)
		switch {
		case c.Generated != "" && def != "":
			def = "generated always as (" + def + ")"
			switch c.Generated {
			case "s":
				def += " stored"
			case "v":
				def += " virtual"
			}
		case c.Identity != "":
			def = strings.TrimSpace("generated " + oneLine(c.Identity, 20) + " as identity " + def)
		}
		rows = append(rows, []string{cell(c.Name, maxNameRunes), cell(c.Type, maxTypeRunes), yesNo(!c.NotNull),
			escape(def), cell(c.Comment, maxCommentRunes)})
	}
	return rows
}

var columnHead = []string{"Column", "Type", "Nullable", "Default", "Comment"}

// constraintKinds name the letters of pg_constraint.contype.
var constraintKinds = map[string]string{
	"p": "primary key", "u": "unique", "c": "check", "f": "foreign key", "x": "exclusion", "n": "not null", "t": "constraint trigger",
}

// constraintOrder is the order the constraints of a table are written in.
var constraintOrder = map[string]int{"p": 0, "u": 1, "c": 2, "f": 3, "x": 4, "n": 5, "t": 6}

func (p *page) constraints(list []Constraint) {
	if len(list) == 0 {
		return
	}
	p.heading("Constraints")
	sorted := append([]Constraint(nil), list...)
	sortBy(sorted, func(a, b Constraint) bool {
		if order(a.Kind) != order(b.Kind) {
			return order(a.Kind) < order(b.Kind)
		}
		return a.Name < b.Name
	})
	for _, c := range sorted {
		kind := constraintKinds[c.Kind]
		if kind == "" {
			kind = "constraint"
		}
		p.b.WriteString("\n" + escapeLine(cleanName(c.Name)) + " (" + kind + ")\n")
		p.clause(c.Definition)
	}
}

func order(kind string) int {
	if n, ok := constraintOrder[kind]; ok {
		return n
	}
	return len(constraintOrder)
}

// clause writes a short definition, cut to maxClauseBytes.
func (p *page) clause(text string) {
	text = strings.ToValidUTF8(text, "�")
	shown, cut := cutBytes(text, maxClauseBytes)
	p.block(shown)
	if cut {
		p.b.WriteString(fmt.Sprintf("\nThe definition was cut at %d bytes.\n", len(shown)))
	}
}

func renderRelation(r *Relation, kind, database, identity string) ([]byte, error) {
	view := r.Kind == RelView || r.Kind == RelMatView
	if view && strings.TrimSpace(r.Definition) == "" {
		return nil, errNoDefinition
	}
	var p page
	p.header(r.Name, kind, r.Schema, database, identity)
	p.para(oneLine(r.Comment, maxCommentRunes))
	if r.Kind == RelPartitioned {
		p.field("Partition key", oneLine(r.PartitionKey, maxTypeRunes))
	}
	if view {
		p.heading("Definition")
		p.definition(r.Definition, r.DefinitionBytes, MaxBodyBytes)
	}
	if len(r.Columns) > 0 {
		p.heading("Columns")
		p.table(columnHead, columnRows(r.Columns))
	}
	p.constraints(r.Constraints)
	if len(r.Indexes) > 0 {
		p.heading("Indexes")
		sorted := append([]Index(nil), r.Indexes...)
		sortBy(sorted, func(a, b Index) bool { return a.Name < b.Name })
		for _, ix := range sorted {
			p.b.WriteString("\n" + escapeLine(cleanName(ix.Name)) + "\n")
			p.clause(ix.Definition)
		}
	}
	if len(r.Triggers) > 0 {
		p.heading("Triggers")
		sorted := append([]Trigger(nil), r.Triggers...)
		sortBy(sorted, func(a, b Trigger) bool { return a.Name < b.Name })
		for _, tg := range sorted {
			p.b.WriteString("\n" + escapeLine(cleanName(tg.Name)) + "\n")
			p.clause(tg.Definition)
		}
	}
	if s := r.Sample; s != nil && !view {
		p.sample(s, qualified(r.Schema, r.Name))
	}
	return p.bytes()
}

// sample writes the rows copied from a table under a heading that says how
// many were read and from where.
func (p *page) sample(s *Sample, from string) {
	rows := s.Rows
	if len(rows) > MaxSamples {
		rows = rows[:MaxSamples]
	}
	count := strconv.Itoa(len(rows)) + " rows"
	if len(rows) == 1 {
		count = "1 row"
	}
	how := "in table order"
	switch s.Order {
	case OrderPrimaryKey:
		how = "ordered by the primary key"
	case OrderCtid:
		how = "ordered by ctid"
	}
	p.heading("Sample rows (" + count + " read from " + from + ", " + how + ")")
	if len(s.Columns) == 0 {
		p.para("The table has no columns to show.")
		return
	}
	if len(rows) == 0 {
		p.para("The table held no rows.")
		return
	}
	head := make([]string, len(s.Columns))
	for i, c := range s.Columns {
		head[i] = cell(c, maxNameRunes)
	}
	out := make([][]string, 0, len(rows))
	for _, row := range rows {
		cells := make([]string, len(head))
		for i := range cells {
			if i < len(row) {
				cells[i] = sampleCell(row[i])
			}
		}
		out = append(out, cells)
	}
	p.table(head, out)
}

// The ways the rows of a sample are ordered.
const (
	OrderPrimaryKey = "primary key"
	OrderCtid       = "ctid"
	OrderTable      = "table order"
)

// sampleCell is one sampled value: one clean line of at most MaxCellRunes
// characters, with an ellipsis when it was cut.
func sampleCell(text string) string {
	clean := oneLine(text, MaxCellRunes+1)
	if utf8.RuneCountInString(clean) > MaxCellRunes {
		rs := []rune(clean)
		clean = strings.TrimRight(string(rs[:MaxCellRunes]), " ") + "…"
	}
	return escape(clean)
}

var volatilities = map[string]string{"i": "immutable", "s": "stable", "v": "volatile"}

func renderFunction(f *Function, kind, database, identity string) ([]byte, error) {
	if strings.TrimSpace(f.Definition) == "" {
		return nil, errNoDefinition
	}
	var p page
	p.header(f.Name, kind, f.Schema, database, identity)
	p.para(oneLine(f.Comment, maxCommentRunes))
	p.field("Signature", cleanName(f.Name)+"("+oneLine(f.Arguments, maxTypeRunes)+")")
	args := oneLine(f.ArgTypes, maxTypeRunes)
	if args == "" {
		args = "none"
	}
	p.field("Argument types", args)
	if !f.Procedure {
		p.field("Returns", oneLine(f.Returns, maxTypeRunes))
	}
	p.field("Language", oneLine(f.Language, maxNameRunes))
	if v := volatilities[f.Volatility]; v != "" {
		p.field("Volatility", v)
	}
	p.heading("Definition")
	p.definition(f.Definition, f.DefinitionBytes, MaxBodyBytes)
	return p.bytes()
}

var typeKinds = map[string]string{"b": "base", "c": "composite", "d": "domain", "e": "enum", "r": "range", "m": "multirange"}

func renderType(t *Type, database, identity string) ([]byte, error) {
	var p page
	p.header(t.Name, kindType, t.Schema, database, identity)
	p.para(oneLine(t.Comment, maxCommentRunes))
	what := typeKinds[t.Kind]
	if what == "" {
		what = "other"
	}
	p.field("Type kind", what)
	switch t.Kind {
	case "e":
		p.heading("Labels")
		p.b.WriteString("\n")
		for _, l := range t.Labels {
			p.b.WriteString("- " + escapeLine(oneLine(l, maxNameRunes)) + "\n")
		}
		if len(t.Labels) == 0 {
			p.b.WriteString("The enum has no labels.\n")
		}
	case "d":
		p.field("Base type", oneLine(t.BaseType, maxTypeRunes))
		p.field("Nullable", yesNo(!t.NotNull))
		p.field("Default", oneLine(t.Default, maxDefaultRunes))
		p.constraints(t.Constraints)
	case "r":
		p.field("Subtype", oneLine(t.Subtype, maxTypeRunes))
	case "c":
		if len(t.Attributes) > 0 {
			p.heading("Attributes")
			rows := columnRows(t.Attributes)
			for i := range rows {
				rows[i] = []string{rows[i][0], rows[i][1], rows[i][4]}
			}
			p.table([]string{"Attribute", "Type", "Comment"}, rows)
		}
	}
	return p.bytes()
}

func renderExtension(e *Extension, database, identity string) ([]byte, error) {
	var p page
	p.header(e.Name, kindExtension, e.Schema, database, identity)
	p.para(oneLine(e.Comment, maxCommentRunes))
	p.field("Version", oneLine(e.Version, maxNameRunes))
	p.para("The objects this extension owns are not copied as objects of their schema.")
	return p.bytes()
}

// sortBy is a stable insertion into order; the lists are short.
func sortBy[T any](list []T, less func(a, b T) bool) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && less(list[j], list[j-1]); j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
}

// parseHeader reads an object file back: the identity its Object line
// names. ok is false for a file that does not have the form.
func parseHeader(data []byte) (identity string, ok bool) {
	// The header is the first lines of the file; a file is never searched
	// further for it.
	head := data
	if len(head) > 64<<10 {
		head = head[:64<<10]
	}
	title, rest, found := strings.Cut(string(head), "\n\n")
	if !found || !strings.HasPrefix(title, "# ") || strings.Contains(title, "\n") {
		return "", false
	}
	lines := strings.SplitN(rest, "\n", 5)
	if len(lines) < 5 {
		return "", false
	}
	for i, prefix := range []string{kindPrefix, schemaPrefix, databasePrefix, objectPrefix} {
		if !strings.HasPrefix(lines[i], prefix) {
			return "", false
		}
	}
	identity = unescape(strings.TrimPrefix(lines[3], objectPrefix))
	if identity == "" || identity != oneLine(identity, len(identity)) {
		return "", false
	}
	return identity, true
}
