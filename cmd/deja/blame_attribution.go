package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/search"
)

// The line answer as JSON, which is what an agent asking about a line actually
// wants: today it has to read the prose above blame's array (#3723).
//
// It is not a row in that array and cannot be one. `deja blame --json` is a
// top-level array of the sessions that discussed a file — a documented,
// additive-only shape — and the line answer is about one line and carries a
// commit, a rule and at most one session. So it is its own object behind its
// own flag, the way `deja stats --impact` is: a caller that asks for the line
// answer gets the object, and every existing consumer of the array sees no
// change at all.
//
// One line of output, deliberately, rather than the indented shape the
// envelopes use. Anything deja prints that names a file becomes evidence about
// that file in the next session's transcript, and blame then reads its own
// answer back (#1330, #3722). A single line is one thing for the recogniser in
// internal/search to drop; an indented object is twelve, and the ones carrying
// the path and the matched text are the ones that would survive.
type lineAnswerJSON struct {
	Kind          string           `json:"kind"`
	SchemaVersion int              `json:"schema_version"`
	File          string           `json:"file"`
	Line          int              `json:"line"`
	Commit        *lineCommitJSON  `json:"commit,omitempty"`
	Attributed    bool             `json:"attributed"`
	Rule          string           `json:"rule,omitempty"`
	Matched       string           `json:"matched,omitempty"`
	Session       *lineSessionJSON `json:"session,omitempty"`
	// SaidBefore is the session's own words in the turn the edit sits in. It
	// is not called the reason: about half of these turns carry one and half
	// say what is about to be done, which is why the field, the prose label
	// and the docs all say what it literally is (#3723).
	SaidBefore string `json:"said_before,omitempty"`
	Prompt     string `json:"prompt,omitempty"`
	TurnGap    string `json:"turn_gap,omitempty"`
	Why        string `json:"why,omitempty"`
}

type lineCommitJSON struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject,omitempty"`
	Author  string `json:"author,omitempty"`
	When    string `json:"when,omitempty"`
}

type lineSessionJSON struct {
	Harness string `json:"harness"`
	ID      string `json:"id"`
	Project string `json:"project,omitempty"`
	Asked   string `json:"asked,omitempty"`
	Ctx     string `json:"ctx"`
}

// lineAnswerKind is what the object says it is, and what the recogniser looks
// for. It is the first field so the marker is on the line however long the rest
// runs.
const lineAnswerKind = "deja.blame-line"

// The two rules, named in the output rather than implied by which field is set:
// replacing the text a commit deleted proves the session made that change,
// having written the line only proves it wrote it once before the commit.
const (
	lineRuleReplaced = "replaced"
	lineRuleWrote    = "wrote"
)

func buildLineAnswer(target search.BlameTarget, c lineCommit, a lineAuthor, found bool, why string) lineAnswerJSON {
	out := lineAnswerJSON{
		Kind:          lineAnswerKind,
		SchemaVersion: jsonout.Version,
		File:          search.SafeLine(target.Base),
		Line:          target.Line,
		Why:           why,
	}
	if c.SHA != "" {
		commit := &lineCommitJSON{
			SHA: c.SHA,
			// A commit subject and author name are free text from a repository
			// deja did not write, the same as a transcript's.
			Subject: search.SafeLine(firstLine(c.Subject)),
			Author:  search.SafeLine(c.Author),
		}
		if !c.When.IsZero() {
			commit.When = c.When.UTC().Format(time.RFC3339)
		}
		out.Commit = commit
	}
	if !found {
		return out
	}
	out.Attributed = true
	out.Rule = lineRuleReplaced
	if a.Wrote {
		out.Rule = lineRuleWrote
	}
	out.Matched = search.SafeLine(a.Matched)
	out.SaidBefore = search.SafeLine(a.Said)
	out.Prompt = search.SafeLine(a.Prompt)
	if a.TurnGap > 0 {
		out.TurnGap = formatOriginGap(a.TurnGap)
	}
	out.Session = &lineSessionJSON{
		Harness: search.SafeLine(a.Session.Harness),
		ID:      a.Session.ID,
		Project: search.SafeLine(a.Session.Project),
		Asked:   search.SafeLine(a.Asked),
		Ctx:     "deja ctx " + shortID(a.Session.ID),
	}
	return out
}

func writeLineAnswerJSON(w io.Writer, answer lineAnswerJSON) error {
	return json.NewEncoder(w).Encode(answer)
}

// blameLineOnly serves `--attribution`: the answer about one line, in prose
// or as the JSON object.
func blameLineOnly(w io.Writer, dir string, target search.BlameTarget, hits []search.BlameHit, mode blameMode) error {
	c, author, found, why := lineAttribution(dir, target, hits)
	switch {
	case mode.JSON:
		return writeLineAnswerJSON(w, buildLineAnswer(target, c, author, found, why))
	case why != "":
		fmt.Fprintf(w, "%s:%d — %s\n", target.Base, target.Line, why)
	default:
		printLineAuthor(w, target, c, author, found)
	}
	return nil
}

// gitStderrLine is the first line git wrote to stderr before it failed.
func gitStderrLine(err error) string {
	var ex *exec.ExitError
	if !errors.As(err, &ex) {
		return ""
	}
	for line := range strings.SplitSeq(string(ex.Stderr), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}
