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

	PDFGeneratedName = pdfGeneratedName
	PDFListQuery     = pdfListQuery
	PDFListFields    = pdfListFields
)

const (
	LockName      = lockName
	DamagedPrefix = damagedPrefix
	StateVersion  = stateVersion

	PDFLockName      = pdfLockName
	PDFDamagedPrefix = pdfDamagedPrefix
	PDFStateVersion  = pdfStateVersion
)

// SetPDFLimit lowers the PDF size ceiling for one test.
func SetPDFLimit(n int64) (restore func()) {
	old := pdfLimit
	pdfLimit = n
	return func() { pdfLimit = old }
}

// TryLock takes the lock of a Google Docs folder, as a running sync does.
func TryLock(path string) (func(), error) { return tryLock(path) }
