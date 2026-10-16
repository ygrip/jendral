package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ygrip/jendral/internal/agentskill"
)

func TestRunSkillReportsOneLinePerHarness(t *testing.T) {
	results := []agentskill.Result{
		{Harness: "codex", State: agentskill.StateConfigured, Detail: "/h/.agents/skills/jendral"},
		{Harness: "claude", State: agentskill.StateNotDetected},
	}
	var out, errOut bytes.Buffer
	code := runSkill([]string{"install"}, &out, &errOut, func() []agentskill.Result { return results }, nil)
	if code != 0 || out.String() != "codex skill: configured (/h/.agents/skills/jendral)\nclaude skill: not detected\n" {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
}

func TestRunSkillUninstallConflictFailsAndUsageIsRejected(t *testing.T) {
	conflict := func() []agentskill.Result {
		return []agentskill.Result{{Harness: "pi", State: agentskill.StateConflict, Detail: "user file"}}
	}
	var out, errOut bytes.Buffer
	if code := runSkill([]string{"uninstall"}, &out, &errOut, nil, conflict); code != 1 || !strings.Contains(out.String(), "pi skill: conflict") {
		t.Fatalf("code=%d out=%q", code, out.String())
	}
	if code := runSkill([]string{"bogus"}, &out, &errOut, nil, nil); code != 2 {
		t.Fatalf("code=%d", code)
	}
}
