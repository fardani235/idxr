package eval

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// write writes one file of a fixture, creating its folder.
func write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// miniJudgments are the judgments of the small fixture: two questions with an
// answer and one without.
func miniJudgments() judgments {
	return judgments{Comment: "The reserved words are: orbit, ganymede.", Questions: []judgment{
		{ID: "tea-temperature", Question: "how hot is the water for green tea?", Paths: []string{"drinks/tea.md"}, Answerable: true},
		{ID: "bread-proof", Question: "how long does the bread dough proof?", Paths: []string{"bread.md"}, Answerable: true},
		{ID: "ganymede-orbit", Question: "what is the orbit of Ganymede?", Answerable: false},
	}}
}

// miniEval builds a small evaluation folder and a folder that stands for the
// repository root: three notes, three judged questions, and no baseline.
func miniEval(t *testing.T, js judgments) (evalDir, repoRoot string) {
	t.Helper()
	repoRoot = t.TempDir()
	write(t, filepath.Join(repoRoot, "go.mod"), "module fixture\n")
	evalDir = filepath.Join(repoRoot, "testdata", "eval")
	notes := filepath.Join(evalDir, "notes")
	write(t, filepath.Join(notes, "drinks", "tea.md"), "# Tea\n\n## Green tea\n\nGreen tea is brewed with water at eighty degrees for two minutes. Hotter water makes the tea bitter.\n\n## Black tea\n\nBlack tea is brewed with boiling water for four minutes.\n")
	write(t, filepath.Join(notes, "drinks", "coffee.md"), "# Coffee\n\n## Filter\n\nFilter coffee uses a medium grind and water just off the boil. The brew takes three minutes.\n")
	write(t, filepath.Join(notes, "bread.md"), "# Bread\n\n## Proof\n\nThe bread dough is left to proof for ninety minutes in a warm kitchen, until it has doubled.\n\n## Bake\n\nThe loaf bakes for forty minutes in a hot oven.\n")
	writeJudgments(t, evalDir, js)
	return evalDir, repoRoot
}

func writeJudgments(t *testing.T, evalDir string, js judgments) {
	t.Helper()
	data, err := json.MarshalIndent(js, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(evalDir, "judgments.json"), string(data))
}

// writeBaseline writes baseline.json with the given top-level objects.
func writeBaseline(t *testing.T, evalDir string, file map[string]baselineSet) {
	t.Helper()
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(evalDir, "baseline.json"), string(data))
}

// flat is a baseline with every metric at value and the default tolerances
// of the deterministic mode.
func flat(value float64) baselineSet {
	set := baselineSet{Metrics: map[string]float64{}, Tolerance: defaultTolerance(modeDeterministic)}
	for _, name := range metricNames {
		set.Metrics[name] = value
	}
	return set
}

// readArtifact reads a result file back.
func readArtifact(t *testing.T, repoRoot, name string) artifact {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, "dist", name))
	if err != nil {
		t.Fatalf("the result was not written: %v", err)
	}
	var a artifact
	if err := decodeStrict(data, &a); err != nil {
		t.Fatalf("the result does not decode: %v\n%s", err, data)
	}
	return a
}

// listener is a loopback address that counts the connections made to it, for
// a test that nothing was contacted.
func listener(t *testing.T) (url string, connections *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	connections = new(atomic.Int64)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			conn.Close()
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return "http://" + ln.Addr().String(), connections
}

// closedPort is a loopback address nothing listens on.
func closedPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return "http://" + addr
}
