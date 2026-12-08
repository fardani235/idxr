//go:build race

package export

// raceDetector says the tests were built with the race detector, which
// makes everything several times slower.
const raceDetector = true
