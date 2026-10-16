package main

import (
	"fmt"
	"io"

	"github.com/ygrip/jendral/internal/agentskill"
)

func skillCommand(args []string, stdout, stderr io.Writer) int {
	return runSkill(args, stdout, stderr, agentskill.Install, agentskill.Uninstall)
}

func runSkill(args []string, stdout, stderr io.Writer, install, uninstall func() []agentskill.Result) int {
	if len(args) != 1 || (args[0] != "install" && args[0] != "uninstall") {
		fmt.Fprintln(stderr, "Usage: jendral skill <install|uninstall>")
		return 2
	}
	run := install
	if args[0] == "uninstall" {
		run = uninstall
	}
	code := 0
	for _, result := range run() {
		line := fmt.Sprintf("%s skill: %s", result.Harness, result.State)
		if result.Detail != "" {
			line += " (" + result.Detail + ")"
		}
		fmt.Fprintln(stdout, line)
		if result.State == agentskill.StateConflict || result.State == agentskill.StateWarning {
			code = 1
		}
	}
	return code
}
