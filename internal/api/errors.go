// Package api is the shared core of the local API and the MCP server: one
// set of operations over the existing session, ask, search, index,
// conversation, doctor, and configuration packages, with one error model,
// one set of limits, and one rule for which workspace a request means.
//
// It imports neither transport. internal/httpapi turns a request into a call
// here and a result into a response; internal/mcp does the same for a tool
// call. Whatever one of them can do, the other does the same way.
//
// Two rules hold for every operation. Nothing leaves the machine that the
// setup screen did not confirm for the folder: ask, search, and index start
// go through session.Open, which decides that, and no call here records a
// confirmation. And nothing is written inside an indexed folder: the only
// state an operation changes is the index, in the cache, and the session
// store, under the state directory.
package api

import (
	"net/http"
)

// The error codes. Each has one HTTP status; see Error.Status.
const (
	CodeBadRequest       = "bad_request"
	CodeUnauthorized     = "unauthorized"
	CodeForbiddenEgress  = "forbidden_egress"
	CodeNotFound         = "not_found"
	CodeNoIndex          = "no_index"
	CodeConflict         = "conflict"
	CodeBusy             = "busy"
	CodeModelUnavailable = "model_unavailable"
	CodeTimeout          = "timeout"
	CodeInternal         = "internal"
	// CodeCancelled is not part of the contract: it reports that the caller
	// went away before the operation finished, so there is nobody to answer.
	// A transport sends nothing for it.
	CodeCancelled = "cancelled"
)

// Error is a refused or failed operation. Message is a sentence for a
// person. It may name a workspace, a folder, a model, or a setting; it never
// holds a secret, and it quotes no passage text. Details are small values a
// client can act on, such as the field that was wrong.
type Error struct {
	Code    string
	Message string
	Details map[string]any
	// RetryAfter is the number of seconds to wait before trying again, for
	// CodeBusy, and 0 otherwise.
	RetryAfter int
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Status is the HTTP status of the error's code.
func (e *Error) Status() int {
	switch e.Code {
	case CodeBadRequest:
		return http.StatusBadRequest
	case CodeUnauthorized:
		return http.StatusUnauthorized
	case CodeForbiddenEgress:
		return http.StatusForbidden
	case CodeNotFound, CodeNoIndex:
		return http.StatusNotFound
	case CodeConflict:
		return http.StatusConflict
	case CodeBusy:
		return http.StatusTooManyRequests
	case CodeModelUnavailable:
		return http.StatusServiceUnavailable
	case CodeTimeout:
		return http.StatusGatewayTimeout
	case CodeCancelled:
		// The status a log line carries for a caller that went away.
		return 499
	}
	return http.StatusInternalServerError
}

// ErrorBody is the error part of an ErrorDocument.
type ErrorBody struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
}

// ErrorDocument is an error as a response carries it:
// {"error":{"code":"...","message":"...","details":{...}}}. The details are
// always an object, and {} when there are none.
type ErrorDocument struct {
	Error ErrorBody `json:"error"`
}

// Document is the error as a response carries it.
func (e *Error) Document() ErrorDocument {
	details := e.Details
	if details == nil {
		details = map[string]any{}
	}
	return ErrorDocument{Error: ErrorBody{Code: e.Code, Message: e.Message, Details: details}}
}

func newError(code, message string, details ...any) *Error {
	e := &Error{Code: code, Message: message}
	for i := 0; i+1 < len(details); i += 2 {
		if e.Details == nil {
			e.Details = map[string]any{}
		}
		if key, ok := details[i].(string); ok {
			e.Details[key] = details[i+1]
		}
	}
	return e
}

func badRequest(message string, details ...any) *Error {
	return newError(CodeBadRequest, message, details...)
}

func notFound(message string, details ...any) *Error {
	return newError(CodeNotFound, message, details...)
}

func conflict(message string, details ...any) *Error {
	return newError(CodeConflict, message, details...)
}

func internal(message string, details ...any) *Error {
	return newError(CodeInternal, message, details...)
}
