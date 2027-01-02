package dataiku

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// APIError describes a non-2xx response from DSS.
type APIError struct {
	Method     string
	Path       string
	StatusCode int
	// Message is the DSS error message when the body was a recognizable
	// error envelope, otherwise the raw (truncated) body.
	Message string
	// Detail carries the DSS "detailedMessage"/"detailedMessageHTML" field.
	Detail string
	// notFound marks a response that means "no such object" although DSS did
	// not answer 404. Global API keys do this: a missing key is a 400. The
	// status is left as DSS sent it, so the message stays true.
	notFound bool
}

func (e *APIError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s: HTTP %d %s", e.Method, e.Path, e.StatusCode, http.StatusText(e.StatusCode))
	if e.Message != "" {
		fmt.Fprintf(&b, ": %s", e.Message)
	}
	if e.Detail != "" && e.Detail != e.Message {
		fmt.Fprintf(&b, " (%s)", e.Detail)
	}
	return b.String()
}

// IsNotFound reports whether err means the object does not exist: a 404, or
// one of the responses DSS uses in place of one. Resource Read methods use
// this to remove an object from state instead of failing the run.
func IsNotFound(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusNotFound || apiErr.notFound
	}
	return false
}

// IsUnauthorized reports whether err is a 401 or 403 from DSS.
func IsUnauthorized(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden
	}
	return false
}

// StatusCode returns the HTTP status carried by err, or 0 if err is not an
// APIError.
func StatusCode(err error) int {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode
	}
	return 0
}

func newAPIError(method, path string, resp *http.Response) *APIError {
	apiErr := &APIError{Method: method, Path: path, StatusCode: resp.StatusCode}
	defer markMissing(apiErr)

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		return apiErr
	}

	// DSS returns {"errorType":..., "message":..., "detailedMessage":...}
	// for most failures, but falls back to HTML for some gateway errors.
	var envelope struct {
		Message         string `json:"message"`
		DetailedMessage string `json:"detailedMessage"`
		ErrorType       string `json:"errorType"`
	}
	if json.Unmarshal(raw, &envelope) == nil && (envelope.Message != "" || envelope.ErrorType != "") {
		apiErr.Message = envelope.Message
		if apiErr.Message == "" {
			apiErr.Message = envelope.ErrorType
		}
		apiErr.Detail = envelope.DetailedMessage
		return apiErr
	}

	apiErr.Message = truncate(strings.TrimSpace(string(raw)), 512)
	return apiErr
}

// markMissing recognises the answers DSS gives in place of a 404 for an object
// that is not there. Measured on DSS 15.2.0, none of it documented:
//
//   - a connection: 400, "Connection 'x' does not exist" on GET and PUT and
//     the same without the quotes on DELETE
//   - a code environment: 500, "Not a file: /python/x/desc.json" on GET and
//     "PYTHON env x doesn't exist" on DELETE
//   - a project, and anything under one: 403, "Failed to read project
//     permissions". A project that exists and that the key may not read is
//     also a 403, but its message is "Action forbidden", so the two do not
//     get confused.
//
// Without this an object deleted in the DSS interface stops every later plan
// at the refresh, and destroy with it, until somebody removes it from state
// by hand. The status is left as DSS sent it, so the message stays true.
func markMissing(e *APIError) {
	switch {
	case e.StatusCode == http.StatusBadRequest && strings.HasPrefix(e.Path, "/admin/connections/"):
		e.notFound = strings.HasPrefix(e.Message, "Connection ") && strings.HasSuffix(e.Message, " does not exist")
	case e.StatusCode == http.StatusInternalServerError && strings.HasPrefix(e.Path, "/admin/code-envs/"):
		e.notFound = (strings.HasPrefix(e.Message, "Not a file: ") && strings.HasSuffix(e.Message, "/desc.json")) ||
			(strings.Contains(e.Message, " env ") && strings.HasSuffix(e.Message, " doesn't exist"))
	case e.StatusCode == http.StatusForbidden && strings.HasPrefix(e.Path, "/projects/"):
		e.notFound = e.Message == "Failed to read project permissions"
	}
}
