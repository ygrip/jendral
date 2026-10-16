package errs

import (
	"encoding/json"
	"errors"
)

type Class int

const (
	Input    Class = 2
	Refusal  Class = 3
	Provider Class = 4
	Runtime  Class = 5
)

type Error struct {
	Class   Class
	Code    string
	Message string
	Hint    string
	Details any
	Cause   error
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }
func (e *Error) Unwrap() error { return e.Cause }
func New(class Class, code, message string) *Error {
	return &Error{Class: class, Code: code, Message: message}
}
func Wrap(class Class, code, message string, cause error) *Error {
	return &Error{Class: class, Code: code, Message: message, Cause: cause}
}
func ExitCode(err error) int {
	var coded *Error
	if errors.As(err, &coded) {
		return int(coded.Class)
	}
	return int(Runtime)
}

type Public struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
	Details any    `json:"details,omitempty"`
}

func PublicError(err error) Public {
	var coded *Error
	if errors.As(err, &coded) {
		return Public{Code: coded.Code, Message: coded.Message, Hint: coded.Hint, Details: coded.Details}
	}
	return Public{Code: "LOCAL_RUNTIME_ERROR", Message: "local runtime error"}
}
func (p Public) JSON() []byte { data, _ := json.Marshal(p); return data }

func InvalidArgument(message string) *Error { return New(Input, "INVALID_ARGUMENT", message) }
func InvalidCursor() *Error {
	return New(Input, "INVALID_CURSOR", "cursor is invalid for this request")
}
func OrgNotConfigured() *Error {
	return New(Input, "ORG_NOT_CONFIGURED", "no Jenkins organization is configured")
}
func OrgNotFound(name string) *Error {
	e := New(Input, "ORG_NOT_FOUND", "configured organization was not found")
	e.Details = map[string]string{"org": name}
	return e
}
func OrgConflict() *Error {
	return New(Input, "ORG_CONFLICT", "selector organization conflicts with requested organization")
}
func CodeOf(err error) string {
	var coded *Error
	if errors.As(err, &coded) {
		return coded.Code
	}
	return ""
}
func JobNotFound(job string) *Error {
	e := New(Input, "JOB_NOT_FOUND", "job was not found")
	e.Details = map[string]string{"job": job}
	return e
}
func BuildNotFound(build string) *Error {
	e := New(Input, "BUILD_NOT_FOUND", "build was not found")
	e.Details = map[string]string{"build": build}
	return e
}
func ParameterRequired(name string) *Error {
	e := New(Input, "PARAMETER_REQUIRED", "required parameter is missing: "+name)
	e.Details = map[string]string{"parameter": name}
	return e
}
func ParameterUnknown(name string) *Error {
	e := New(Input, "PARAMETER_UNKNOWN", "unknown build parameter: "+name)
	if name != "" {
		e.Details = map[string]string{"parameter": name}
	}
	return e
}
func ParameterInvalid(name, message string, allowed []string) *Error {
	e := New(Input, "PARAMETER_INVALID", message)
	details := map[string]any{"parameter": name}
	if len(allowed) > 0 {
		details["allowed"] = allowed
	}
	e.Details = details
	return e
}
