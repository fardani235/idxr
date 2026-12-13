package gdocs

// Names the tests outside the package use.
var (
	FileName      = fileName
	DocContent    = docContent
	ParseHeader   = parseHeader
	CleanBody     = cleanBody
	Escape        = escape
	ListQuery     = listQuery
	ListFields    = listFields
	GeneratedName = generatedName
)

const (
	LockName      = lockName
	DamagedPrefix = damagedPrefix
	StateVersion  = stateVersion
)

// TryLock takes the lock of a Google Docs folder, as a running sync does.
func TryLock(path string) (func(), error) { return tryLock(path) }
