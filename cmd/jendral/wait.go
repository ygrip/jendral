package main

import (
	"context"
	"fmt"
	"github.com/ygrip/jendral/internal/buildwait"
	"io"
)

func runWaitWorker(ctx context.Context, id string, stderr io.Writer) int {
	m, e := buildwait.New()
	if e == nil {
		e = m.Run(ctx, id, service)
	}
	if e != nil {
		fmt.Fprintln(stderr, "wait worker failed")
		return 1
	}
	return 0
}
func waitCommand(args []string, stdout, stderr io.Writer) int {
	set, _ := parse("build "+args[0], args[1:], stderr)
	jsonOutput := set.Bool("json", false, "")
	org := set.String("org", "", "")
	stage := set.String("stage", "", "")
	poll := set.String("poll", "5s", "")
	timeout := set.Int("timeout", 300, "seconds")
	if e := set.Parse(reformat(args[1:])); e != nil {
		return 2
	}
	pos := set.Args()
	m, e := buildwait.New()
	if e != nil {
		return output(stdout, stderr, *jsonOutput, "", nil, e)
	}
	if args[0] == "wait-list" {
		if len(pos) != 0 {
			return 2
		}
		v, e := m.List()
		return output(stdout, stderr, *jsonOutput, "", v, e)
	}
	if len(pos) != 1 {
		return 2
	}
	var v buildwait.Receipt
	switch args[0] {
	case "wait":
		s, err := service()
		if err != nil {
			return output(stdout, stderr, *jsonOutput, *org, nil, err)
		}
		v, e = m.Start(s, pos[0], *org, *stage, *poll, *timeout)
	case "wait-status", "wait-result":
		v, e = m.Status(pos[0])
	case "wait-cancel":
		v, e = m.Cancel(pos[0])
	case "wait-resume":
		v, e = m.Resume(pos[0])
	default:
		return 2
	}
	return output(stdout, stderr, *jsonOutput, v.Org, v, e)
}
