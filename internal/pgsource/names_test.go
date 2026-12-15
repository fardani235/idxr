package pgsource

import (
	"fmt"
	"strings"
	"testing"
)

// Task 4.2: the names that reach the file system.
func TestSanitize(t *testing.T) {
	for in, want := range map[string]string{
		"orders":             "orders",
		"Order_Items":        "order-items",
		"  spaced  out  ":    "spaced-out",
		"café ÆØ ß":          "cafe-aeo-ss",
		"a/b\\c..d":          "a-b-c-d",
		"../../etc/passwd":   "etc-passwd",
		"x\x00y\nz\x1b[2J":   "x-y-z-2j",
		"日本語":                "",
		"---":                "",
		"":                   "",
		"CON":                "con",
		"integer, text[]":    "integer-text",
		"public.\"My Type\"": "public-my-type",
	} {
		if got := sanitize(in); got != want {
			t.Errorf("sanitize(%q) = %q, want %q", in, got, want)
		}
		if got := sanitize(in); got != "" && !componentForm.MatchString(got) {
			t.Errorf("sanitize(%q) = %q is not of the generated form", in, got)
		}
	}
}

func TestFit(t *testing.T) {
	if got := fit("orders", ".md", "k"); got != "orders.md" {
		t.Fatalf("%q", got)
	}
	// Nothing usable remains: object.
	if got := fit("", ".md", "k"); got != "object.md" {
		t.Fatalf("%q", got)
	}
	// A long base is cut and gets the short hash of its key; two long
	// names that share their beginning still differ.
	long := strings.Repeat("abcdefghi-", 30)
	a, b := fit(long+"x", ".md", "table s."+long+"x"), fit(long+"y", ".md", "table s."+long+"y")
	for _, name := range []string{a, b, fit(long, "-123456.md", "k"), fit(long, "-4294967295-0a1b2c3d.md", "k")} {
		if len(name) > MaxNameBytes || !fileForm.MatchString(name) {
			t.Errorf("%q: %d bytes", name, len(name))
		}
	}
	if a == b {
		t.Fatalf("two long names got one file name: %q", a)
	}
	if len(a) != MaxNameBytes || !strings.HasSuffix(a, "-"+shortHash("table s."+long+"x")+".md") {
		t.Fatalf("%q", a)
	}
	// Exactly at the limit nothing is cut.
	exact := strings.Repeat("a", MaxNameBytes-3)
	if got := fit(exact, ".md", "k"); got != exact+".md" {
		t.Fatalf("%q", got)
	}
}

func TestSchemaDirs(t *testing.T) {
	dirs := schemaDirs([]string{"public", "My Schema", "my_schema", "my-schema", "extensions", "日本", "한국", strings.Repeat("s", 300)})
	if dirs["public"] != "public" {
		t.Fatalf("%v", dirs)
	}
	// The first name in order keeps the plain directory; a later one that
	// sanitizes alike gets the short hash of its own name.
	if dirs["My Schema"] != "my-schema" || dirs["my-schema"] != "my-schema-"+shortHash("my-schema") ||
		dirs["my_schema"] != "my-schema-"+shortHash("my_schema") {
		t.Fatalf("%v", dirs)
	}
	// The directory of the extensions is not a schema's.
	if dirs["extensions"] != "extensions-"+shortHash("extensions") {
		t.Fatalf("%v", dirs)
	}
	if dirs["日本"] != "object" || dirs["한국"] != "object-"+shortHash("한국") {
		t.Fatalf("%v", dirs)
	}
	seen := map[string]bool{}
	for schema, dir := range dirs {
		if seen[dir] || len(dir) > MaxNameBytes || !componentForm.MatchString(dir) || dir == dirExtensions {
			t.Errorf("%q -> %q", schema, dir)
		}
		seen[dir] = true
	}
	// The result does not depend on the order the schemas are listed in.
	again := schemaDirs([]string{"my-schema", "my_schema", "My Schema"})
	for _, s := range []string{"my-schema", "my_schema", "My Schema"} {
		if again[s] != dirs[s] {
			t.Errorf("%q: %q and %q", s, again[s], dirs[s])
		}
	}
}

func named(snap *Snapshot) map[string]string {
	out := map[string]string{}
	for _, o := range objects(snap) {
		out[o.identity] = o.file
	}
	return out
}

func TestObjectPaths(t *testing.T) {
	long := strings.Repeat("very_long_name_", 10)
	snap := &Snapshot{
		Relations: []Relation{
			{OID: 1, Schema: "public", Name: "orders", Kind: RelTable},
			{OID: 2, Schema: "public", Name: "events", Kind: RelPartitioned},
			{OID: 3, Schema: "public", Name: "big_orders", Kind: RelView},
			{OID: 4, Schema: "public", Name: "totals", Kind: RelMatView},
			// Names that differ only in case, or in characters that are not
			// kept, would be one file.
			{OID: 5, Schema: "public", Name: "Orders", Kind: RelTable},
			{OID: 6, Schema: "public", Name: "orders!", Kind: RelTable},
			// A path separator, a control character, and no ASCII at all.
			{OID: 7, Schema: "public", Name: "../../escape", Kind: RelTable},
			{OID: 8, Schema: "public", Name: "a\x00b\nc", Kind: RelTable},
			{OID: 9, Schema: "public", Name: "日本語", Kind: RelTable},
			{OID: 10, Schema: "public", Name: "한국어", Kind: RelTable},
			{OID: 11, Schema: "public", Name: long, Kind: RelTable},
			// A kind this build does not copy is not an object.
			{OID: 12, Schema: "public", Name: "foreign", Kind: "f"},
			{OID: 13, Schema: "Sales Team", Name: "orders", Kind: RelTable},
			{OID: 14, Schema: "sales_team", Name: "orders", Kind: RelTable},
		},
		Functions: []Function{
			{OID: 20, Schema: "public", Name: "order_total", ArgTypes: "integer, text"},
			{OID: 21, Schema: "public", Name: "order_total", ArgTypes: "bigint"},
			{OID: 22, Schema: "public", Name: "order_total", ArgTypes: ""},
			{OID: 23, Schema: "public", Name: "touch", ArgTypes: "bigint", Procedure: true},
			{OID: 24, Schema: "public", Name: "wide", ArgTypes: strings.Repeat("timestamp with time zone, ", 40) + "text"},
			{OID: 25, Schema: "public", Name: "wide", ArgTypes: strings.Repeat("timestamp with time zone, ", 40) + "integer"},
		},
		Types:      []Type{{OID: 30, Schema: "public", Name: "mood", Kind: "e"}},
		Extensions: []Extension{{OID: 40, Name: "pgcrypto", Schema: "public"}, {OID: 41, Name: "uuid-ossp", Schema: "public"}},
	}
	got := named(snap)
	want := map[string]string{
		"table public.orders":                        "public/tables/orders.md",
		"partitioned table public.events":            "public/tables/events.md",
		"view public.big_orders":                     "public/views/big-orders.md",
		"materialized view public.totals":            "public/views/totals.md",
		"table public.Orders":                        "public/tables/orders-5.md", // sorts before "orders", so it is first...
		"table public.orders!":                       "public/tables/orders-6.md",
		"table public.../../escape":                  "public/tables/escape.md",
		"table public.ab c":                          "public/tables/ab-c.md",
		"table public.日本語":                           "public/tables/object.md",
		"table public.한국어":                           "public/tables/object-10.md",
		"function public.order_total(integer, text)": "public/functions/order-total-integer-text.md",
		"function public.order_total(bigint)":        "public/functions/order-total-bigint.md",
		"function public.order_total()":              "public/functions/order-total.md",
		"procedure public.touch(bigint)":             "public/functions/touch-bigint.md",
		"type public.mood":                           "public/types/mood.md",
		"extension pgcrypto":                         "extensions/pgcrypto.md",
		"extension uuid-ossp":                        "extensions/uuid-ossp.md",
		"table Sales Team.orders":                    "sales-team/tables/orders.md",
		"table sales_team.orders":                    "sales-team-" + shortHash("sales_team") + "/tables/orders.md",
	}
	// The objects are named in the order of their identities, so the first
	// of two names that sanitize alike keeps the plain name: "Orders" sorts
	// before "orders".
	want["table public.Orders"] = "public/tables/orders.md"
	want["table public.orders"] = "public/tables/orders-1.md"
	for id, file := range want {
		if got[id] != file {
			t.Errorf("%s: %q, want %q", id, got[id], file)
		}
	}
	if len(got) != 22 {
		t.Errorf("%d objects: %v", len(got), got)
	}
	seen := map[string]string{}
	for id, file := range got {
		if other, dup := seen[strings.ToLower(file)]; dup {
			t.Errorf("%s and %s share %s", id, other, file)
		}
		seen[strings.ToLower(file)] = id
		kind := strings.SplitN(id, " public.", 2)[0]
		for _, k := range []string{kindPartitioned, kindMatView, kindTable, kindView, kindFunction, kindProcedure, kindType, kindExtension} {
			if strings.HasPrefix(id, k+" ") {
				kind = k
				break
			}
		}
		if !validPath(file, kind) {
			t.Errorf("%s: %q is not a generated path for a %s", id, file, kind)
		}
		for _, part := range strings.Split(file, "/") {
			if len(part) > MaxNameBytes {
				t.Errorf("%s: the component %q is %d bytes", id, part, len(part))
			}
		}
		if strings.Contains(file, "..") || strings.ContainsAny(file, "\\\x00\n") {
			t.Errorf("%s: %q", id, file)
		}
	}
	// The two long overloads differ, in a name that is still short.
	a := got["function public.wide("+strings.Repeat("timestamp with time zone, ", 40)+"text)"]
	b := got["function public.wide("+strings.Repeat("timestamp with time zone, ", 40)+"integer)"]
	if a == "" || b == "" || a == b {
		t.Fatalf("%q %q", a, b)
	}
	if !strings.HasPrefix(got["table public."+long], "public/tables/very-long-name-") {
		t.Fatalf("%q", got["table public."+long])
	}
}

// Two objects whose names differ only in characters that are never written
// have one clean identity; the later one carries its object ID.
func TestIdentitiesAreUnique(t *testing.T) {
	objs := objects(&Snapshot{Relations: []Relation{
		{OID: 7, Schema: "s", Name: "a b", Kind: RelTable},
		{OID: 9, Schema: "s", Name: "a\nb", Kind: RelTable},
		{OID: 8, Schema: "s", Name: "a\u200b b", Kind: RelTable},
	}})
	var ids, files []string
	for _, o := range objs {
		ids = append(ids, o.identity)
		files = append(files, o.file)
	}
	if fmt.Sprint(ids) != "[table s.a b table s.a b [oid 8] table s.a b [oid 9]]" {
		t.Fatalf("%q", ids)
	}
	if fmt.Sprint(files) != "[s/tables/a-b.md s/tables/a-b-8.md s/tables/a-b-9.md]" {
		t.Fatalf("%q", files)
	}
}

func TestValidPath(t *testing.T) {
	good := map[string]string{
		"public/tables/orders.md":          kindTable,
		"public/tables/events.md":          kindPartitioned,
		"public/views/v.md":                kindView,
		"public/views/m.md":                kindMatView,
		"public/functions/f-integer.md":    kindFunction,
		"public/functions/p.md":            kindProcedure,
		"public/types/mood.md":             kindType,
		"extensions/pgcrypto.md":           kindExtension,
		"a-b-0a1b2c3d/tables/object-12.md": kindTable,
		strings.Repeat("a", 100) + "/tables/" + strings.Repeat("b", 97) + ".md": kindTable,
	}
	for file, kind := range good {
		if !validPath(file, kind) {
			t.Errorf("%q is refused for a %s", file, kind)
		}
	}
	bad := map[string]string{
		"orders.md":                               kindTable,
		"public/orders.md":                        kindTable,
		"public/tables/orders.md":                 kindView, // the directory of another kind
		"public/views/orders.md":                  kindTable,
		"public/tables/orders.md ":                kindTable,
		"public/tables/Orders.md":                 kindTable,
		"public/tables/orders.txt":                kindTable,
		"public/tables/.hidden.md":                kindTable,
		"public/tables/../../x.md":                kindTable,
		"../tables/x.md":                          kindTable,
		"/etc/tables/x.md":                        kindTable,
		"public/tables/a/b.md":                    kindTable,
		"public//x.md":                            kindTable,
		"public\\tables\\x.md":                    kindTable,
		"extensions/tables/x.md":                  kindTable, // the extensions directory is no schema
		"extensions/x.md":                         kindTable,
		"public/tables/x.md":                      kindExtension,
		"extensions/a/x.md":                       kindExtension,
		"public/tables/y.md":                      "sequence",
		"":                                        kindTable,
		"public/tables/-x.md":                     kindTable,
		"public/tables/x-.md":                     kindTable,
		"public/tables/x--y.md":                   kindTable,
		"pub lic/tables/x.md":                     kindTable,
		strings.Repeat("a", 101) + "/tables/x.md": kindTable,
		"public/tables/" + strings.Repeat("b", 98) + ".md": kindTable,
		"public/tables/.tmp-0123456789abcdef":              kindTable,
		".idxr-db.db":                                      kindTable,
	}
	for file, kind := range bad {
		if validPath(file, kind) {
			t.Errorf("%q is accepted for a %s", file, kind)
		}
	}
}
