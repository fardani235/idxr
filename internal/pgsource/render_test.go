package pgsource

import (
	"strings"
	"testing"
)

// rendered is the file of the one object of a snapshot.
func rendered(t *testing.T, snap *Snapshot) (string, *object) {
	t.Helper()
	objs := objects(snap)
	if len(objs) != 1 {
		t.Fatalf("%d objects", len(objs))
	}
	data, err := objs[0].render("app", objs[0].identity)
	if err != nil {
		t.Fatal(err)
	}
	// Every file reads back as its own object.
	if id, ok := parseHeader(data); !ok || id != objs[0].identity {
		t.Fatalf("the header reads back as %q, %v:\n%s", id, ok, data)
	}
	return string(data), objs[0]
}

func wantAll(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("the file lacks %q:\n%s", want, text)
		}
	}
}

// insideFences reports whether every line of body is inside a fenced block
// of text that is closed.
func fencesAreClosed(t *testing.T, text string) {
	t.Helper()
	open := ""
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimLeft(line, "`")
		ticks := line[:len(line)-len(trimmed)]
		switch {
		case open == "" && len(ticks) >= 3:
			open = ticks
		case open != "" && ticks == open && trimmed == "":
			open = ""
		}
	}
	if open != "" {
		t.Errorf("a fence is left open:\n%s", text)
	}
}

// Task 5.1: a table, with everything a table has.
func TestRenderTable(t *testing.T) {
	text, o := rendered(t, &Snapshot{Relations: []Relation{{
		OID: 1, Schema: "public", Name: "orders", Kind: RelTable, Comment: "Orders placed\nby customers.",
		Columns: []Column{
			{Name: "id", Type: "bigint", NotNull: true, Identity: "always"},
			{Name: "customer_id", Type: "bigint", NotNull: true, Comment: "Who ordered"},
			{Name: "total", Type: "numeric(10,2)", Default: "0"},
			{Name: "status", Type: "public.order_status", Default: "'new'::public.order_status"},
			{Name: "label", Type: "text", Default: "upper(status::text)", Generated: "s"},
		},
		Constraints: []Constraint{
			{Name: "orders_total_check", Kind: "c", Definition: "CHECK (total >= 0)"},
			{Name: "orders_customer_fk", Kind: "f", Definition: "FOREIGN KEY (customer_id) REFERENCES public.customers(id)"},
			{Name: "orders_pkey", Kind: "p", Definition: "PRIMARY KEY (id)"},
			{Name: "orders_no_overlap", Kind: "x", Definition: "EXCLUDE USING gist (id WITH =)"},
			{Name: "orders_code_key", Kind: "u", Definition: "UNIQUE (label)"},
		},
		Indexes: []Index{
			{Name: "orders_pkey", Definition: "CREATE UNIQUE INDEX orders_pkey ON public.orders USING btree (id)"},
			{Name: "orders_customer_idx", Definition: "CREATE INDEX orders_customer_idx ON public.orders USING btree (customer_id)"},
		},
		Triggers: []Trigger{{Name: "orders_stamp", Definition: "CREATE TRIGGER orders_stamp BEFORE INSERT ON public.orders FOR EACH ROW EXECUTE FUNCTION public.stamp()"}},
	}}})
	if o.identity != "table public.orders" || o.file != "public/tables/orders.md" {
		t.Fatalf("%+v", o)
	}
	if !strings.HasPrefix(text, "# orders\n\nKind: table\nSchema: public\nDatabase: app\nObject: table public.orders\n\nOrders placed by customers.\n") {
		t.Fatalf("the header:\n%s", text)
	}
	wantAll(t, text,
		"## Columns\n\n| Column | Type | Nullable | Default | Comment |\n| --- | --- | --- | --- | --- |\n",
		"| id | bigint | no | generated always as identity |  |\n",
		"| customer_id | bigint | no |  | Who ordered |\n",
		"| total | numeric(10,2) | yes | 0 |  |\n",
		"| status | public.order_status | yes | 'new'\\:\\:public.order_status |  |\n",
		"| label | text | yes | generated always as (upper(status\\:\\:text)) stored |  |\n",
		"## Constraints\n", "orders_pkey (primary key)\n\n```sql\nPRIMARY KEY (id)\n```\n",
		"orders_code_key (unique)", "orders_total_check (check)", "orders_customer_fk (foreign key)", "orders_no_overlap (exclusion)",
		"## Indexes\n", "orders_customer_idx\n\n```sql\nCREATE INDEX orders_customer_idx",
		"## Triggers\n\norders_stamp\n\n```sql\nCREATE TRIGGER orders_stamp BEFORE INSERT",
	)
	// The order is fixed: the primary key first, then unique, check,
	// foreign key, and exclusion, and the indexes by name.
	order := []string{"orders_pkey (primary key)", "orders_code_key (unique)", "orders_total_check (check)",
		"orders_customer_fk (foreign key)", "orders_no_overlap (exclusion)", "## Indexes", "\norders_customer_idx\n", "\norders_pkey\n", "## Triggers"}
	at := -1
	for _, part := range order {
		i := strings.Index(text, part)
		if i <= at {
			t.Fatalf("%q is out of order:\n%s", part, text)
		}
		at = i
	}
	// No sample, no partition key, and no time in the file.
	for _, not := range []string{"Sample rows", "Partition key", "Definition"} {
		if strings.Contains(text, not) {
			t.Errorf("the file holds %q", not)
		}
	}
	fencesAreClosed(t, text)
	if !strings.HasSuffix(text, "\n") || strings.HasSuffix(text, "\n\n") {
		t.Errorf("the file does not end in one line break")
	}
}

func TestRenderPartitionedTableViewAndMaterializedView(t *testing.T) {
	text, o := rendered(t, &Snapshot{Relations: []Relation{{OID: 2, Schema: "public", Name: "events", Kind: RelPartitioned,
		PartitionKey: "RANGE (at)", Columns: []Column{{Name: "at", Type: "date", NotNull: true}}}}})
	if o.file != "public/tables/events.md" {
		t.Fatalf("%q", o.file)
	}
	wantAll(t, text, "Kind: partitioned table\n", "Object: partitioned table public.events\n", "\nPartition key: RANGE (at)\n", "| at | date | no |")

	text, o = rendered(t, &Snapshot{Relations: []Relation{{OID: 3, Schema: "public", Name: "big_orders", Kind: RelView, Comment: "Large ones",
		Definition: " SELECT id,\n    total\n   FROM public.orders\n  WHERE total > 100;", Columns: []Column{{Name: "id", Type: "bigint"}, {Name: "total", Type: "numeric"}},
		// A view is never sampled, whatever the snapshot holds.
		Sample: &Sample{Columns: []string{"id"}, Rows: [][]string{{"1"}}}}}})
	if o.file != "public/views/big-orders.md" {
		t.Fatalf("%q", o.file)
	}
	wantAll(t, text, "Kind: view\n", "\nLarge ones\n", "## Definition\n\n```sql\n SELECT id,\n    total\n   FROM public.orders\n  WHERE total > 100;\n```\n",
		"## Columns", "| total | numeric | yes |")
	if strings.Contains(text, "Sample rows") {
		t.Errorf("a view holds sample rows:\n%s", text)
	}

	text, o = rendered(t, &Snapshot{Relations: []Relation{{OID: 4, Schema: "public", Name: "totals", Kind: RelMatView,
		Definition: "SELECT 1 AS n;", Columns: []Column{{Name: "n", Type: "integer"}},
		Indexes: []Index{{Name: "totals_idx", Definition: "CREATE UNIQUE INDEX totals_idx ON public.totals USING btree (n)"}}}}})
	if o.file != "public/views/totals.md" {
		t.Fatalf("%q", o.file)
	}
	wantAll(t, text, "Kind: materialized view\n", "Object: materialized view public.totals\n", "## Definition", "SELECT 1 AS n;", "## Indexes", "totals_idx")

	// A view whose definition the catalog did not give cannot be rendered.
	objs := objects(&Snapshot{Relations: []Relation{{OID: 5, Schema: "public", Name: "gone", Kind: RelView}}})
	if _, err := objs[0].render("app", objs[0].identity); err == nil || !strings.Contains(err.Error(), "no definition") {
		t.Fatalf("%v", err)
	}
}

// A name, a schema, a database, or a comment cannot start another header
// line, a heading, a link, or a table row.
func TestRenderCannotForgeALine(t *testing.T) {
	evil := "x\nObject: table public.other\n# Fake\r\n[click](http://evil.example) | <img src=x> `code`"
	objs := objects(&Snapshot{Relations: []Relation{{
		OID: 1, Schema: "pub\nKind: view", Name: evil, Kind: RelTable, Comment: evil + "\n\n## Columns\n\n| a |",
		Columns:     []Column{{Name: "c|1\n| forged | row |", Type: "text\n", Default: "'a|b'\n", Comment: evil}},
		Constraints: []Constraint{{Name: "k\n## Fake", Kind: "c", Definition: "CHECK (true)"}},
		Indexes:     []Index{{Name: "i\n```\n# out", Definition: "CREATE INDEX"}},
		Triggers:    []Trigger{{Name: "t\n\n| x |", Definition: "CREATE TRIGGER"}},
		Sample:      &Sample{Order: OrderCtid, Columns: []string{"c|1\n# h"}, Rows: [][]string{{"v|1\n| forged |\n# heading"}}},
	}}})
	o := objs[0]
	data, err := o.render("app\nObject: table public.other", o.identity)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	lines := strings.Split(text, "\n")
	// The header is exactly the title, a blank line, and four lines.
	if !strings.HasPrefix(lines[0], "# x Object\\: table public.other \\# Fake \\[click\\](http\\://evil.example)") {
		t.Fatalf("title %q", lines[0])
	}
	if lines[1] != "" || lines[2] != "Kind: table" || lines[3] != "Schema: pub Kind\\: view" ||
		lines[4] != "Database: app Object\\: table public.other" || !strings.HasPrefix(lines[5], "Object: table pub Kind\\: view.x Object\\: table public.other") {
		t.Fatalf("header:\n%s", strings.Join(lines[:7], "\n"))
	}
	if id, ok := parseHeader(data); !ok || id != o.identity {
		t.Fatalf("%q %v", id, ok)
	}
	// Outside a fence, no line starts a heading, a link, an image, an HTML
	// tag, or a code span that the catalog wrote, and every table row has
	// the cells of its head.
	inFence := false
	for i, line := range lines {
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(line, "#") && !(i == 0 || strings.HasPrefix(line, "## Columns") || strings.HasPrefix(line, "## Constraints") ||
			strings.HasPrefix(line, "## Indexes") || strings.HasPrefix(line, "## Triggers") || strings.HasPrefix(line, "## Sample rows")) {
			t.Errorf("line %d is a heading the tool did not write: %q", i, line)
		}
		for _, r := range []string{" [click](", " <img", " `code`"} {
			if strings.Contains(line, r) {
				t.Errorf("line %d holds %q unescaped: %q", i, r, line)
			}
		}
		if strings.HasPrefix(line, "Object: ") && i != 5 {
			t.Errorf("line %d is a second Object line: %q", i, line)
		}
		if strings.HasPrefix(line, "|") {
			cells := 0
			for j := 0; j < len(line); j++ {
				if line[j] == '\\' {
					j++
					continue
				}
				if line[j] == '|' {
					cells++
				}
			}
			if cells != 6 && cells != 2 {
				t.Errorf("line %d has %d cell bars: %q", i, cells, line)
			}
		}
	}
	if inFence {
		t.Error("a fence is left open")
	}
	if strings.ContainsAny(text, "\r\x00") {
		t.Error("the file holds a control character")
	}
}

// A definition that holds backticks stays inside its fence.
func TestRenderFencesADefinitionThatHoldsBackticks(t *testing.T) {
	body := "CREATE FUNCTION f() ...\n```\n# not a heading\n````\nmore ``````` ticks\n~~~\n"
	text, _ := rendered(t, &Snapshot{Functions: []Function{{OID: 1, Schema: "public", Name: "f", Language: "plpgsql", Volatility: "v",
		Returns: "void", Definition: body}}})
	i := strings.Index(text, "## Definition\n\n")
	block := text[i+len("## Definition\n\n"):]
	fence := block[:strings.Index(block, "sql\n")]
	if len(fence) != 8 || strings.Trim(fence, "`") != "" {
		t.Fatalf("the fence is %q", fence)
	}
	if !strings.HasSuffix(block, "\n~~~\n"+fence+"\n") {
		t.Fatalf("the block does not end with its fence:\n%s", block)
	}
	if strings.Count(block, fence) != 2 {
		t.Fatalf("the fence appears %d times", strings.Count(block, fence))
	}
	fencesAreClosed(t, text)
}

// Task 5.2: functions and procedures.
func TestRenderFunctionAndProcedure(t *testing.T) {
	text, o := rendered(t, &Snapshot{Functions: []Function{{OID: 1, Schema: "public", Name: "order_total",
		ArgTypes: "integer, text", Arguments: "cust integer, note text DEFAULT ''::text", Returns: "numeric", Language: "plpgsql", Volatility: "s",
		Definition: "CREATE OR REPLACE FUNCTION public.order_total(cust integer, note text DEFAULT ''::text)\n RETURNS numeric\n LANGUAGE plpgsql\n STABLE\nAS $function$ BEGIN RETURN 1; END; $function$\n",
		Comment:    "Adds up a customer's orders"}}})
	if o.identity != "function public.order_total(integer, text)" || o.file != "public/functions/order-total-integer-text.md" {
		t.Fatalf("%+v", o)
	}
	wantAll(t, text, "# order_total\n\nKind: function\nSchema: public\nDatabase: app\nObject: function public.order_total(integer, text)\n",
		"\nAdds up a customer's orders\n", "\nSignature: order_total(cust integer, note text DEFAULT ''\\:\\:text)\n",
		"\nArgument types: integer, text\n", "\nReturns: numeric\n", "\nLanguage: plpgsql\n", "\nVolatility: stable\n",
		"## Definition\n\n```sql\nCREATE OR REPLACE FUNCTION public.order_total(", "AS $function$ BEGIN RETURN 1; END; $function$\n```\n")
	if strings.Contains(text, "was cut") {
		t.Errorf("a short body has a cut note")
	}

	// A SQL-standard body is in the definition like any other.
	text, _ = rendered(t, &Snapshot{Functions: []Function{{OID: 2, Schema: "public", Name: "add", ArgTypes: "integer, integer",
		Arguments: "a integer, b integer", Returns: "integer", Language: "sql", Volatility: "i",
		Definition: "CREATE OR REPLACE FUNCTION public.add(a integer, b integer)\n RETURNS integer\n LANGUAGE sql\n IMMUTABLE\nBEGIN ATOMIC\n SELECT (a + b);\nEND\n"}}})
	wantAll(t, text, "Volatility: immutable", "BEGIN ATOMIC\n SELECT (a + b);\nEND\n```")

	text, o = rendered(t, &Snapshot{Functions: []Function{{OID: 3, Schema: "public", Name: "touch", Procedure: true, ArgTypes: "",
		Language: "sql", Volatility: "v", Definition: "CREATE OR REPLACE PROCEDURE public.touch()\n LANGUAGE sql\nAS $procedure$ SELECT 1 $procedure$\n"}}})
	if o.identity != "procedure public.touch()" || o.file != "public/functions/touch.md" {
		t.Fatalf("%+v", o)
	}
	wantAll(t, text, "Kind: procedure\n", "\nSignature: touch()\n", "\nArgument types: none\n", "\nLanguage: sql\n",
		"\nVolatility: volatile\n", "CREATE OR REPLACE PROCEDURE")
	for _, not := range []string{"Returns:"} {
		if strings.Contains(text, not) {
			t.Errorf("a procedure has %q", not)
		}
	}
	// A function the catalog gave no definition for cannot be rendered.
	objs := objects(&Snapshot{Functions: []Function{{OID: 4, Schema: "public", Name: "gone"}}})
	if _, err := objs[0].render("app", objs[0].identity); err == nil {
		t.Fatal("a function without a definition was rendered")
	}
}

// A body over the cap is cut, and a note names the original size.
func TestRenderCapsALongBody(t *testing.T) {
	line := "  -- " + strings.Repeat("é", 30) + "\n" // 66 bytes
	body := "CREATE FUNCTION big() AS $$\n" + strings.Repeat(line, 6000) + "$$"
	if len(body) <= MaxBodyBytes {
		t.Fatalf("the body is only %d bytes", len(body))
	}
	text, _ := rendered(t, &Snapshot{Functions: []Function{{OID: 1, Schema: "public", Name: "big", Language: "sql", Volatility: "v", Definition: body}}})
	i := strings.Index(text, "```sql\n")
	j := strings.LastIndex(text, "\n```\n")
	written := text[i+len("```sql\n") : j]
	if len(written) > MaxBodyBytes || len(written) < MaxBodyBytes-4 {
		t.Fatalf("%d bytes of the body were written", len(written))
	}
	if !strings.HasPrefix(body, written) {
		t.Fatal("what was written is not the first part of the body")
	}
	wantAll(t, text, "\nThe definition was cut at ", " bytes; the original is "+itoa(len(body))+" bytes.\n")
	if !strings.HasSuffix(text, "bytes.\n") {
		t.Fatalf("the note is not at the end: %q", text[len(text)-80:])
	}
	// The server cut the body already and gave the size it measured.
	text, _ = rendered(t, &Snapshot{Functions: []Function{{OID: 1, Schema: "public", Name: "big", Language: "sql", Volatility: "v",
		Definition: "CREATE FUNCTION short()", DefinitionBytes: 5_000_000}}})
	wantAll(t, text, "The definition was cut at 23 bytes; the original is 5000000 bytes.")
	// The same cap holds for the definition of a view.
	text, _ = rendered(t, &Snapshot{Relations: []Relation{{OID: 2, Schema: "public", Name: "wide", Kind: RelView, Definition: strings.Repeat("SELECT 1 UNION\n", 20000)}}})
	wantAll(t, text, "The definition was cut at ", "the original is 300000 bytes.")
	if len(text) > MaxBodyBytes+1000 {
		t.Fatalf("the view file is %d bytes", len(text))
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func TestRenderTypes(t *testing.T) {
	text, o := rendered(t, &Snapshot{Types: []Type{{OID: 1, Schema: "public", Name: "mood", Kind: "e", Comment: "How it feels",
		Labels: []string{"sad", "ok", "very happy", "- dash", "#1"}}}})
	if o.identity != "type public.mood" || o.file != "public/types/mood.md" {
		t.Fatalf("%+v", o)
	}
	wantAll(t, text, "# mood\n\nKind: type\nSchema: public\nDatabase: app\nObject: type public.mood\n", "\nHow it feels\n", "\nType kind: enum\n",
		"## Labels\n\n- sad\n- ok\n- very happy\n- \\- dash\n- \\#1\n")

	text, _ = rendered(t, &Snapshot{Types: []Type{{OID: 2, Schema: "public", Name: "positive", Kind: "d", BaseType: "integer", NotNull: true, Default: "1",
		Constraints: []Constraint{{Name: "positive_check", Kind: "c", Definition: "CHECK (VALUE > 0)"}}}}})
	wantAll(t, text, "\nType kind: domain\n", "\nBase type: integer\n", "\nNullable: no\n", "\nDefault: 1\n", "positive_check (check)\n\n```sql\nCHECK (VALUE > 0)\n```")

	text, _ = rendered(t, &Snapshot{Types: []Type{{OID: 3, Schema: "public", Name: "span", Kind: "r", Subtype: "numeric"}}})
	wantAll(t, text, "\nType kind: range\n", "\nSubtype: numeric\n")

	text, _ = rendered(t, &Snapshot{Types: []Type{{OID: 4, Schema: "public", Name: "pair", Kind: "c",
		Attributes: []Column{{Name: "left_side", Type: "integer"}, {Name: "right_side", Type: "text", Comment: "the other"}}}}})
	wantAll(t, text, "\nType kind: composite\n", "## Attributes\n\n| Attribute | Type | Comment |\n| --- | --- | --- |\n| left_side | integer |  |\n| right_side | text | the other |\n")

	text, _ = rendered(t, &Snapshot{Types: []Type{{OID: 5, Schema: "public", Name: "raw", Kind: "b"}}})
	wantAll(t, text, "\nType kind: base\n")
}

func TestRenderExtension(t *testing.T) {
	text, o := rendered(t, &Snapshot{Extensions: []Extension{{OID: 1, Name: "pgcrypto", Version: "1.3", Schema: "public", Comment: "cryptographic functions"}}})
	if o.identity != "extension pgcrypto" || o.file != "extensions/pgcrypto.md" {
		t.Fatalf("%+v", o)
	}
	if text != "# pgcrypto\n\nKind: extension\nSchema: public\nDatabase: app\nObject: extension pgcrypto\n\ncryptographic functions\n\nVersion: 1.3\n\n"+
		"The objects this extension owns are not copied as objects of their schema.\n" {
		t.Fatalf("%q", text)
	}
}

// Task 2.3: the sample rows in a table's file.
func TestRenderSampleRows(t *testing.T) {
	long := strings.Repeat("word ", 40)
	table := Relation{OID: 1, Schema: "public", Name: "people", Kind: RelTable,
		Columns: []Column{{Name: "id", Type: "bigint"}, {Name: "name", Type: "text"}, {Name: "photo", Type: "bytea"}},
		Sample: &Sample{Order: OrderPrimaryKey, Columns: []string{"id", "name", "photo"},
			Rows: [][]string{{"1", "Ann", "(5 bytes)"}, {"2", long, "NULL"}, {"3", "line\nbreak | bar", "NULL"}}}}
	text, o := rendered(t, &Snapshot{Relations: []Relation{table}})
	if !o.sampled {
		t.Fatal("the object is not marked as sampled")
	}
	wantAll(t, text, "## Sample rows (3 rows read from public.people, ordered by the primary key)\n\n| id | name | photo |\n| --- | --- | --- |\n| 1 | Ann | (5 bytes) |\n",
		"| 3 | line break \\| bar | NULL |\n")
	// A long cell is cut to the limit and marked.
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "| 2 |") {
			cell := strings.TrimSpace(strings.Split(line, "|")[2])
			if !strings.HasSuffix(cell, "…") || len([]rune(cell)) > MaxCellRunes+1 || !strings.HasPrefix(long, strings.TrimSuffix(cell, "…")) {
				t.Fatalf("the long cell is %q", cell)
			}
		}
	}
	for order, want := range map[string]string{OrderCtid: "ordered by ctid", OrderTable: "in table order"} {
		table.Sample = &Sample{Order: order, Columns: []string{"id"}, Rows: [][]string{{"1"}}}
		text, _ = rendered(t, &Snapshot{Relations: []Relation{table}})
		wantAll(t, text, "## Sample rows (1 row read from public.people, "+want+")")
	}
	// No rows, and more rows than the limit.
	table.Sample = &Sample{Order: OrderCtid, Columns: []string{"id"}}
	text, _ = rendered(t, &Snapshot{Relations: []Relation{table}})
	wantAll(t, text, "## Sample rows (0 rows read from public.people, ordered by ctid)\n\nThe table held no rows.\n")
	table.Sample = &Sample{Order: OrderCtid, Columns: []string{"id"}, Rows: [][]string{{"1"}, {"2"}, {"3"}, {"4"}, {"5"}, {"6"}, {"7"}}}
	text, _ = rendered(t, &Snapshot{Relations: []Relation{table}})
	if strings.Contains(text, "| 6 |") || !strings.Contains(text, "(5 rows read") {
		t.Fatalf("more than %d rows were written:\n%s", MaxSamples, text)
	}
	// Without a sample there is no section.
	table.Sample = nil
	text, o = rendered(t, &Snapshot{Relations: []Relation{table}})
	if strings.Contains(text, "Sample") || o.sampled {
		t.Fatalf("%s", text)
	}
}

func TestParseHeader(t *testing.T) {
	good := "# orders\n\nKind: table\nSchema: public\nDatabase: app\nObject: table public.orders\n\nbody\n"
	if id, ok := parseHeader([]byte(good)); !ok || id != "table public.orders" {
		t.Fatalf("%q %v", id, ok)
	}
	for _, bad := range []string{
		"",
		"# orders\n",
		"orders\n\nKind: table\nSchema: public\nDatabase: app\nObject: table public.orders\n",
		"# orders\nKind: table\nSchema: public\nDatabase: app\nObject: table public.orders\n",
		"# orders\n\nSchema: public\nKind: table\nDatabase: app\nObject: table public.orders\n",
		"# orders\n\nKind: table\nSchema: public\nDatabase: app\n\nObject: table public.orders\n",
		"# orders\n\nKind: table\nSchema: public\nDatabase: app\nObject: \n",
		"# orders\n\nKind: table\nSchema: public\nDatabase: app\nObject: table  public.orders\n",
		"# orders\n\nKind: table\nSchema: public\nDatabase: app\nobject: table public.orders\n",
		"# orders\n\nKind: table\nSchema: public\nDatabase: app\nObject: table public.orders",
		"# My notes\n\nSomething I wrote.\n\nObject: table public.orders\n",
	} {
		if id, ok := parseHeader([]byte(bad)); ok {
			t.Errorf("%q reads as %q", bad, id)
		}
	}
}

// An object whose description is over the file limit is refused, not cut.
func TestRenderRefusesAFileThatIsTooLarge(t *testing.T) {
	cols := make([]Column, 0, 1600)
	for i := 0; i < 1600; i++ {
		cols = append(cols, Column{Name: "c", Type: "text", Comment: strings.Repeat("😀", 2000), Default: strings.Repeat("x", 1000)})
	}
	objs := objects(&Snapshot{Relations: []Relation{{OID: 1, Schema: "public", Name: "wide", Kind: RelTable, Columns: cols}}})
	if _, err := objs[0].render("app", objs[0].identity); err == nil || !strings.Contains(err.Error(), "over the limit") {
		t.Fatalf("%v", err)
	}
}
