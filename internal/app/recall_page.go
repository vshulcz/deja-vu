package app

import (
	"fmt"
	"strconv"
	"strings"
)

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

// AboutCount formats n with an "about " prefix when about is set.
func AboutCount(n int, about bool) string {
	if about {
		return fmt.Sprintf("about %d", n)
	}
	return strconv.Itoa(n)
}

// FormatContextOthersNote reports how many other sessions matched the query
// behind a single-session context digest, returning empty when hits < 2.
func FormatContextOthersNote(hits int, about bool) string {
	if hits < 2 {
		return ""
	}
	return fmt.Sprintf("\n%s other session%s matched this question — call the deja tool in \"recall\" mode (or recall) for the list if this one does not answer it.\n",
		AboutCount(hits-1, about), pluralS(hits-1))
}
