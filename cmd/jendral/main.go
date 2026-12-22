package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
)

var Version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "_wait-worker":
		if len(args) != 2 {
			return 2
		}
		return runWaitWorker(ctx, args[1], stderr)
	case "version":
		fmt.Fprintln(stdout, Version)
		return 0
	case "doctor":
		return doctorCommand(ctx, args[1:], stdout, stderr)

	case "org":
		return orgCommand(ctx, args[1:], stdin, stdout, stderr)
	case "config":
		return configCommand(args[1:], stdout, stderr)
	case "job":
		return jobCommand(ctx, args[1:], stdout, stderr)
	case "build":
		return buildCommand(ctx, args[1:], stdout, stderr)
	case "scan":
		return scanCommand(ctx, args[1:], stdout, stderr)
	case "mcp":
		if len(args) > 1 && args[1] == "install" {
			return installMCP(args[2:], stdout, stderr)
		}
		return runMCP(ctx, args[1:], stderr)
	case "skill":
		return skillCommand(args[1:], stdout, stderr)
	case "help", "--help", "-h":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		usage(stderr)
		return 2
	}
}

func usage(out io.Writer) {
	fmt.Fprint(out, "Usage: jendral <command> [options]\n\nCommands:\n  version\n  doctor [--org NAME] [--json]\n  org <setup|show|list|default|edit|remove|test|bind|unbind|current>\n  config <path|show|validate|reload>\n  job <list|search|get|parameters>\n  build <list|get|log|artifact|start|stop|wait|wait-status|wait-result|wait-list|wait-cancel|wait-resume>\n  scan <organization|repository> [log]\n  mcp <install>\n  skill <install|uninstall>\n")
}
