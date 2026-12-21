//go:build dejabench

package main

func init() {
	benchBuildTagEnabled = true
	helpHidden = buildHelpHiddenCommands()
	completionHiddenCommands = buildCompletionHiddenCommands()
}
