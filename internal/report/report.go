package report

import (
	"encoding/json"
	"fmt"
	"github.com/ygrip/jendral/internal/errs"
	"io"
)

type Envelope struct {
	SchemaVersion int    `json:"schemaVersion"`
	Org           string `json:"org,omitempty"`
	Data          any    `json:"data"`
}
type ErrorEnvelope struct {
	SchemaVersion int         `json:"schemaVersion"`
	Error         errs.Public `json:"error"`
}

func JSON(out io.Writer, org string, data any) error {
	return json.NewEncoder(out).Encode(Envelope{SchemaVersion: 1, Org: org, Data: data})
}
func ErrorJSON(out io.Writer, err error) error {
	return json.NewEncoder(out).Encode(ErrorEnvelope{SchemaVersion: 1, Error: errs.PublicError(err)})
}
func Error(out io.Writer, jsonOutput bool, err error) int {
	if jsonOutput {
		_ = ErrorJSON(out, err)
	} else {
		fmt.Fprintln(out, errs.PublicError(err).Code+": "+errs.PublicError(err).Message)
	}
	return errs.ExitCode(err)
}
