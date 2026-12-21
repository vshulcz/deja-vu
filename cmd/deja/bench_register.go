//go:build dejabench

package main

func init() {
	commands["bench"] = func(_ string, rest []string) error { return runBench(rest) }
	delete(retiredCommandReplacements, "bench")
	commandSpecs = append(commandSpecs, CommandSpec{
		Name:             "bench",
		HelpHidden:       true,
		CompletionHidden: true,
		Flags: []FlagSpec{
			{Name: "--json"},
			{Name: "--seed", TakesValue: true},
		},
		SubcommandFlags: []FlagSpec{
			{Name: "--delivery"},
		},
	})
	flagsOfOtherCommands = buildFlagsOfOtherCommands()
}
