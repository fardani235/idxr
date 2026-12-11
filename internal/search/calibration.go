package search

// Calibration is one measurement of an embedding model on the calibration
// corpus in testdata/calibration: short notes in English, Indonesian, and
// Chinese, each with a paraphrase that shares no word with the note and a
// question about nothing in the corpus.
//
// The floor of a model sits above HighestUnrelated and below LowestParaphrase,
// each by CalibrationMargin at least. A unit test pins the table of floors to
// these records, and the live calibration test (IDXR_LIVE_OLLAMA=1 for a
// local model, IDXR_LIVE_REMOTE=1 for the configured API endpoint) measures
// them again and fails when the floor no longer separates the two.
type Calibration struct {
	// Model is the model as its backend names it.
	Model string
	// Date is when it was measured, YYYY-MM-DD.
	Date string
	// Languages are the languages of the corpus the two scores are taken
	// over: the ones the floor separates. They are every language of the
	// corpus unless Limit says otherwise.
	Languages []string
	// LowestParaphrase is the lowest cosine between a paraphrase and the
	// passage of the note it means.
	LowestParaphrase float32
	// HighestUnrelated is the highest cosine between a question about
	// nothing in the corpus and any passage.
	HighestUnrelated float32
	// Limit is the known limit, in a sentence: what the floor does not
	// separate. It is "" when the floor separates the whole corpus. A
	// language that cannot be separated is recorded here and not forced
	// into the two scores.
	Limit string
}

// CalibrationMargin is the least distance a floor keeps from the highest
// unrelated score below it and from the lowest paraphrase above it.
const CalibrationMargin = 0.02

// Calibrations are the recorded measurements, one per calibrated model
// family. A family reachable under two names, with and without its
// publisher, is measured once.
//
// nomic-embed-text was measured with the local service, and
// qwen/qwen3-embedding-8b through the API endpoint, whose scores move by a
// few thousandths between runs. The model documents a query instruction; on
// this corpus the instruction lowered the paraphrases more (0.0847 against
// 0.0294), leaving a narrower gap than the plain form. A question is embedded as a
// document is, and the floor belongs to that form: 0.37 sits between the
// lowest paraphrase of 0.4368 and the highest unrelated score of 0.3119.
var Calibrations = []Calibration{
	{
		Model: "nomic-embed-text", Date: "2026-12-11",
		Languages:        []string{"en"},
		LowestParaphrase: 0.5781, HighestUnrelated: 0.4664,
		Limit: "Indonesian and Chinese are not separated: the model was trained on English, and in those languages " +
			"a question about nothing in the notes scores up to 0.77 against a passage of the same language, above " +
			"paraphrases at 0.61. No floor fits them; the floor is the one that separates English.",
	},
	{
		Model: "qwen/qwen3-embedding-8b", Date: "2026-12-11",
		Languages:        []string{"en", "id", "zh"},
		LowestParaphrase: 0.4368, HighestUnrelated: 0.3119,
	},
}

// CalibrationFor is the recorded measurement of the family a model belongs
// to: the record whose name starts, without its publisher, as the model's
// does in the table of floors.
func CalibrationFor(model string) (Calibration, bool) {
	family := floorFamily(model)
	if family == "" {
		return Calibration{}, false
	}
	for _, c := range Calibrations {
		if floorFamily(c.Model) == family {
			return c, true
		}
	}
	return Calibration{}, false
}
