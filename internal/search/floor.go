package search

import "strings"

// DefaultFloor is the relevance floor for an embedding model this build has
// no calibrated value for: a middle value for an unknown scale.
const DefaultFloor float32 = 0.40

// knownFloors are the calibrated relevance floors, by the start of the
// embedding model's name. The longest matching start wins, and the name is
// compared without regard to case.
//
// A floor is measured, not guessed: it sits above the highest score an
// unrelated question reaches and below the lowest score of a paraphrase that
// shares no word with its passage, on the calibration corpus in
// testdata/calibration. The measurements each value rests on are recorded in
// calibration.go, and a test pins the two together.
var knownFloors = []struct {
	prefix string
	floor  float32
}{
	{"nomic-embed-text", floorNomic},
	{"qwen3-embedding", floorQwen3},
	{"qwen/qwen3-embedding", floorQwen3},
}

// The calibrated values. The same model is reachable under two names, with
// and without its publisher, so its floor is one constant.
const (
	floorNomic float32 = 0.50
	floorQwen3 float32 = 0.37
)

// floorFamily is the table prefix a model matches, without a publisher: the
// name of its family. It is "" for a model the table does not know.
func floorFamily(model string) string {
	model = strings.ToLower(strings.TrimSpace(model))
	best := ""
	for _, k := range knownFloors {
		if strings.HasPrefix(model, k.prefix) && len(k.prefix) > len(best) {
			best = k.prefix
		}
	}
	return best[strings.LastIndexByte(best, '/')+1:]
}

// KnownFloor looks an embedding model up in the table of calibrated floors.
func KnownFloor(model string) (floor float32, known bool) {
	model = strings.ToLower(strings.TrimSpace(model))
	best := -1
	for _, k := range knownFloors {
		if strings.HasPrefix(model, k.prefix) && len(k.prefix) > best {
			best, floor = len(k.prefix), k.floor
		}
	}
	return floor, best >= 0
}

// FloorFor is the relevance floor for the vectors of an embedding model: the
// calibrated value of a known model, and DefaultFloor for any other.
func FloorFor(model string) float32 {
	if floor, ok := KnownFloor(model); ok {
		return floor
	}
	return DefaultFloor
}

// FloorSource says where a relevance floor came from.
type FloorSource string

const (
	// FloorFromSetting: search.min_cosine is above zero.
	FloorFromSetting FloorSource = "setting"
	// FloorFromTable: the model has a calibrated floor.
	FloorFromTable FloorSource = "model table"
	// FloorFromDefault: the model is not known, and DefaultFloor is used.
	FloorFromDefault FloorSource = "default"
)

// EffectiveFloor is the relevance floor a search runs with and where it came
// from. setting is search.min_cosine: above zero it is the floor, whatever
// the model. Otherwise the floor follows model, which is the model that
// produced the vectors being scored.
//
// A setting outside 0..1 is not a floor and is ignored; the configuration
// refuses one before it gets here.
func EffectiveFloor(setting float64, model string) (float32, FloorSource) {
	if setting > 0 && setting <= 1 {
		return float32(setting), FloorFromSetting
	}
	if floor, ok := KnownFloor(model); ok {
		return floor, FloorFromTable
	}
	return DefaultFloor, FloorFromDefault
}
