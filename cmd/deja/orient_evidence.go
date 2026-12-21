package main

import (
	"time"

	"github.com/vshulcz/deja-vu/internal/orient"
)

type orientItem = orient.Item

type orientEvidence = orient.Evidence

func emptyOrientEvidence() orientEvidence {
	return orient.EmptyEvidence()
}

// Some harnesses timestamp the session but omit timestamps on later rows.
// Use the session update only for undated events, before filtering or ranking.
func orientEventTime(at, updated time.Time) time.Time {
	return orient.EventTime(at, updated)
}

type orientHistory = orient.History

func newOrientHistory(dir string, scope []string, activation string, since time.Duration) *orientHistory {
	return orient.NewHistory(dir, scope, activation, activeClientForPolicy(), since)
}
