package search

// WithFloorForTest sets the floor of every table entry that starts with
// prefix, and returns a function that restores the table.
func WithFloorForTest(prefix string, floor float32) (restore func()) {
	saved := knownFloors
	changed := append(knownFloors[:0:0], knownFloors...)
	for i := range changed {
		if len(changed[i].prefix) >= len(prefix) && changed[i].prefix[:len(prefix)] == prefix {
			changed[i].floor = floor
		}
	}
	knownFloors = changed
	return func() { knownFloors = saved }
}

// KnownFloorPrefixes are the model name prefixes of the table of floors.
func KnownFloorPrefixes() []string {
	out := make([]string, len(knownFloors))
	for i, k := range knownFloors {
		out[i] = k.prefix
	}
	return out
}
