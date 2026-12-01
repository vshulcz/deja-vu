package app

import "strings"

// RecallBodyBudget computes the remaining character budget for recall hits after
// frame overhead, optional header blocks, env delivery, and dated prefix.
func RecallBodyBudget(totalBudget, frameOverhead int, brief, blameHead, env, dated string) int {
	budget := totalBudget - frameOverhead - len(env) - len(dated)
	if brief != "" {
		budget -= len(brief) + 2
	}
	if blameHead != "" {
		budget -= len(blameHead) + 2
	}
	return budget
}

// AssembleRecallBody joins optional header blocks, hit text, and env suffix for
// recall framing, stripping leading newlines from env when the body is blank.
func AssembleRecallBody(text, brief, blameHead, env string) string {
	if blameHead != "" {
		if strings.TrimSpace(text) != "" {
			text = blameHead + "\n\n" + text
		} else {
			text = blameHead
		}
	}
	if brief != "" {
		text = brief + "\n\n" + text
	}
	if env != "" && strings.TrimSpace(text) == "" {
		env = strings.TrimLeft(env, "\n")
	}
	return text + env
}
