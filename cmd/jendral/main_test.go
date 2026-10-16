package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ygrip/jendral/internal/orgconfig"
)

func TestRunVersionAndShiftedOptions(t *testing.T) {
	var out, err bytes.Buffer
	if code := run(context.Background(), []string{"version"}, nil, &out, &err); code != 0 || out.String() != "dev\n" {
		t.Fatalf("version %d %q %q", code, out.String(), err.String())
	}
	got := reformat([]string{"qa/regression", "--org", "work", "--json"})
	want := []string{"--org", "work", "--json", "qa/regression"}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("%v", got)
		}
	}
}

func TestPromptSetupOrgUsesSecureTokenReference(t *testing.T) {
	var output bytes.Buffer
	org, err := promptSetupOrg(strings.NewReader("https://jenkins.example.com\nalice\nJENDRAL_WORK_TOKEN\n"), &output, "work", orgconfig.Org{})
	if err != nil {
		t.Fatal(err)
	}
	if org.URL != "https://jenkins.example.com" || org.Username != "alice" || org.Token != (orgconfig.Token{Type: "env", Value: "JENDRAL_WORK_TOKEN"}) {
		t.Fatalf("org=%#v", org)
	}
	if !strings.Contains(output.String(), "Token environment variable") {
		t.Fatalf("prompt=%q", output.String())
	}
}

func TestOutputRendersReadableJSONAndSuppressesNil(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := output(&stdout, &stderr, false, "", map[string]any{"jobs": []string{"one"}}, nil); code != 0 || !json.Valid(stdout.Bytes()) {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	if code := output(&stdout, &stderr, false, "", nil, nil); code != 0 || stdout.Len() != 0 {
		t.Fatalf("code=%d stdout=%q", code, stdout.String())
	}
}
