package search

import "testing"

// conversation-aware-retrieval 1.1: the floor follows the model's name.
func TestFloorFor(t *testing.T) {
	for _, c := range []struct {
		model string
		floor float32
		known bool
	}{
		// Each prefix, as a bare name, with a tag, and with a size.
		{"nomic-embed-text", 0.50, true},
		{"nomic-embed-text:latest", 0.50, true},
		{"nomic-embed-text-v2-moe", 0.50, true},
		{"qwen3-embedding", floorQwen3, true},
		{"qwen3-embedding:8b", floorQwen3, true},
		{"qwen/qwen3-embedding-8b", floorQwen3, true},
		{"qwen/qwen3-embedding-0.6b", floorQwen3, true},
		// Case and surrounding space do not matter.
		{"Nomic-Embed-Text", 0.50, true},
		{"Qwen/Qwen3-Embedding-8B", floorQwen3, true},
		{"  QWEN3-EMBEDDING:4b\n", floorQwen3, true},
		// Near misses are not known: a prefix is the start of the name.
		{"nomic-embed", DefaultFloor, false},
		{"nomic-embed-tex", DefaultFloor, false},
		{"nomic_embed_text", DefaultFloor, false},
		{"my-nomic-embed-text", DefaultFloor, false},
		{"qwen3", DefaultFloor, false},
		{"qwen3:0.6b", DefaultFloor, false},
		{"qwen/qwen3", DefaultFloor, false},
		{"qwen2-embedding", DefaultFloor, false},
		{"someone/qwen3-embedding-8b", DefaultFloor, false},
		// Unknown models and no model.
		{"text-embedding-3-small", DefaultFloor, false},
		{"mxbai-embed-large", DefaultFloor, false},
		{"", DefaultFloor, false},
		{"   ", DefaultFloor, false},
	} {
		floor, known := KnownFloor(c.model)
		if known != c.known || (known && floor != c.floor) {
			t.Errorf("KnownFloor(%q) = %v, %v; want %v, %v", c.model, floor, known, c.floor, c.known)
		}
		if got := FloorFor(c.model); got != c.floor {
			t.Errorf("FloorFor(%q) = %v, want %v", c.model, got, c.floor)
		}
	}
	if DefaultFloor != 0.40 {
		t.Errorf("the default floor is %v", DefaultFloor)
	}
}

// Two prefixes that overlap: the longer one decides, whatever the order of
// the table.
func TestFloorForLongestPrefix(t *testing.T) {
	saved := knownFloors
	defer func() { knownFloors = saved }()
	for _, table := range [][]struct {
		prefix string
		floor  float32
	}{
		{{"embed-", 0.2}, {"embed-large", 0.6}, {"embed-large-v2", 0.7}},
		{{"embed-large-v2", 0.7}, {"embed-large", 0.6}, {"embed-", 0.2}},
	} {
		knownFloors = table
		for model, want := range map[string]float32{
			"embed-small": 0.2, "embed-large": 0.6, "embed-large-v1": 0.6, "embed-large-v2": 0.7, "EMBED-LARGE-V2:q8": 0.7,
			"embed": DefaultFloor,
		} {
			if got := FloorFor(model); got != want {
				t.Errorf("FloorFor(%q) = %v, want %v", model, got, want)
			}
		}
	}
}

func TestEffectiveFloor(t *testing.T) {
	for _, c := range []struct {
		setting float64
		model   string
		floor   float32
		source  FloorSource
	}{
		{0, "nomic-embed-text", 0.50, FloorFromTable},
		{0, "qwen/qwen3-embedding-8b", floorQwen3, FloorFromTable},
		{0, "embed-x", DefaultFloor, FloorFromDefault},
		{0, "", DefaultFloor, FloorFromDefault},
		// The setting wins, whatever the model.
		{0.35, "nomic-embed-text", 0.35, FloorFromSetting},
		{0.35, "embed-x", 0.35, FloorFromSetting},
		{1, "", 1, FloorFromSetting},
		// A value the configuration would refuse is not a floor.
		{-0.2, "nomic-embed-text", 0.50, FloorFromTable},
		{1.5, "embed-x", DefaultFloor, FloorFromDefault},
	} {
		floor, source := EffectiveFloor(c.setting, c.model)
		if floor != c.floor || source != c.source {
			t.Errorf("EffectiveFloor(%v, %q) = %v, %s; want %v, %s", c.setting, c.model, floor, source, c.floor, c.source)
		}
	}
}

// The scenario of the specification: a passage at 0.45 is returned under the
// default floor of an unknown model, and not under a known model's 0.50.
func TestUnknownModelDefaultAdmitsWhatAKnownFloorRefuses(t *testing.T) {
	const cosine = 0.45
	if !(cosine >= FloorFor("some-new-embedder")) {
		t.Errorf("the default floor %v refuses %v", FloorFor("some-new-embedder"), cosine)
	}
	if cosine >= FloorFor("nomic-embed-text") {
		t.Errorf("the floor of nomic-embed-text, %v, admits %v", FloorFor("nomic-embed-text"), cosine)
	}
}
