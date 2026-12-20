//go:build race

package extract

// raceDetector says the tests were built with the race detector, which
// makes everything several times slower and holds several times the memory.
const raceDetector = true
