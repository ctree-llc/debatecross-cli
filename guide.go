package main

import (
	_ "embed"
	"fmt"
)

//go:embed guide.md
var guideMarkdown string

const skillHeader = `---
name: debatecross
description: DebateCross CLI で、複数の AI による討論を依頼して判断の材料を得る。
---

`

func (a app) guide(args []string) error {
	switch {
	case len(args) == 0 || (len(args) == 2 && args[0] == "--format" && args[1] == "agents"):
		_, err := fmt.Fprint(a.stdout, guideMarkdown)
		return err
	case len(args) == 2 && args[0] == "--format" && args[1] == "skill":
		_, err := fmt.Fprint(a.stdout, skillHeader, guideMarkdown)
		return err
	default:
		return commandFailure{exitInput, "使い方は `dcx guide [--format agents|skill]` です。"}
	}
}
