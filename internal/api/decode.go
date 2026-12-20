package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"idxr/internal/safetext"
)

// MaxBodyBytes is the largest request body, and the largest set of tool
// arguments, that is read: 64 KiB.
const MaxBodyBytes = 64 << 10

// Decode reads one JSON object from data into v, which points to a request
// struct. It is the one decoder of both transports, so a body and a set of
// tool arguments are accepted or refused by the same rules:
//
//   - data is at most MaxBodyBytes and valid UTF-8;
//   - it is one JSON object, with nothing but white space after it;
//   - every key is a field of v: an unknown key is refused, and a "folder"
//     key is refused with the reason, because a folder given for one request
//     is not a workspace;
//   - every value has the type of its field.
//
// Empty data is an object without keys. A refusal is CodeBadRequest, names
// the field when there is one, and quotes no value.
func Decode(data []byte, v any) *Error {
	if len(data) > MaxBodyBytes {
		return badRequest("The request body is larger than 64 KiB.", "limit_bytes", MaxBodyBytes)
	}
	if !utf8.Valid(data) {
		return badRequest("The request body is not valid UTF-8 text.")
	}
	trimmed := bytes.TrimLeft(data, " \t\r\n")
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] != '{' {
		return badRequest("The request body must be one JSON object.")
	}
	// A folder is refused by name, whatever else the object holds: the
	// reason is one a caller can act on, and "unknown field" is not.
	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &top); err == nil {
		for key := range top {
			if strings.EqualFold(key, "folder") {
				return folderRefused()
			}
		}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return decodeError(err)
	}
	// One value and no more: a second object, or anything else after the
	// first, is not a request this server guesses the meaning of.
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return badRequest("The request body holds more than one JSON value.")
	}
	return nil
}

// unknownFieldPrefix is how encoding/json reports a key the struct does not
// have. The key follows, quoted.
const unknownFieldPrefix = "json: unknown field "

func decodeError(err error) *Error {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		field := fieldName(typeErr.Field)
		want := "another type"
		switch typeErr.Type.Kind().String() {
		case "string":
			want = "a string"
		case "bool":
			want = "true or false"
		case "int", "int64":
			want = "a whole number"
		case "ptr":
			want = jsonKind(typeErr.Type.Elem().Kind().String())
		}
		if field == "" {
			return badRequest("The request body must be one JSON object.")
		}
		return badRequest("The field "+field+" must be "+want+".", "field", field)
	}
	if text := err.Error(); strings.HasPrefix(text, unknownFieldPrefix) {
		field := fieldName(strings.Trim(strings.TrimPrefix(text, unknownFieldPrefix), `"`))
		if strings.EqualFold(field, "folder") {
			return folderRefused()
		}
		return badRequest("The field "+field+" is not known.", "field", field)
	}
	return badRequest("The request body is not valid JSON.")
}

// FolderRefusedText is why a folder is not accepted in a request.
const FolderRefusedText = "A folder is not accepted: a folder given for one request is not a workspace. Name a workspace instead."

func folderRefused() *Error { return badRequest(FolderRefusedText, "field", "folder") }

func jsonKind(kind string) string {
	switch kind {
	case "string":
		return "a string"
	case "bool":
		return "true or false"
	case "int", "int64":
		return "a whole number"
	}
	return "another type"
}

// fieldName is a key of a request made safe to put in a message: one line,
// without what a terminal would act on, and short. The key came from the
// caller, so it is not trusted to be a name.
func fieldName(name string) string {
	return safetext.Truncate(safetext.Line(name), 64)
}
