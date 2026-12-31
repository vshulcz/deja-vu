package main

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// FlagSpec describes a CLI flag accepted by a command or one of its subcommands.
type FlagSpec struct {
	Name       string
	Short      string
	TakesValue bool
}

// CommandSpec is the single metadata definition for a CLI command, linking its
// parser flags, help visibility, completion script presence, and bare-search guards.
type CommandSpec struct {
	Name             string
	Flags            []FlagSpec
	SubcommandFlags  []FlagSpec
	HelpHidden       bool
	CompletionHidden bool
}

// FlagNames returns the declared long and short flag names for the command itself.
func (s CommandSpec) FlagNames() []string {
	out := make([]string, 0, len(s.Flags))
	for _, f := range s.Flags {
		if f.Name != "" {
			out = append(out, f.Name)
		} else if f.Short != "" {
			out = append(out, f.Short)
		}
	}
	return out
}

// ValueFlagNames returns every flag (long and short) across the command and its
// subcommands that expects a following argument value.
func (s CommandSpec) ValueFlagNames() []string {
	var out []string
	for _, f := range slices.Concat(s.Flags, s.SubcommandFlags) {
		if !f.TakesValue {
			continue
		}
		if f.Short != "" {
			out = append(out, f.Short)
		}
		if f.Name != "" {
			out = append(out, f.Name)
		}
	}
	return out
}

var commandSpecs = []CommandSpec{
	{
		Name: "blame",
		Flags: []FlagSpec{
			{Name: "--all"},
			{Name: "--all-projects"},
			{Name: "--json"},
			{Name: "--harness", TakesValue: true},
			{Name: "--project", TakesValue: true},
			{Name: "--since", TakesValue: true},
			{Name: "--attribution"},
			{Name: "--scope", TakesValue: true},
		},
	},
	{Name: "completion"},
	{
		Name: "context",
		Flags: []FlagSpec{
			{Name: "--scope", TakesValue: true},
		},
	},
	{
		Name: "ctx",
		Flags: []FlagSpec{
			{Name: "--scope", TakesValue: true},
		},
	},
	{
		Name: "delete",
		Flags: []FlagSpec{
			{Name: "--dry-run"},
			{Name: "--yes"},
			{Name: "--sessions-from", TakesValue: true},
			{Name: "--defer-rebuild"},
			{Name: "--json"},
		},
	},
	{
		Name: "doctor",
		Flags: []FlagSpec{
			{Name: "--json"},
			{Name: "--offline"},
			{Name: "--deep"},
			{Name: "--all"},
			{Name: "--sources"},
			{Name: "--secrets"},
			{Name: "--fail-on-secrets"},
			{Name: "--verify"},
		},
	},
	{Name: "embed"},
	{
		Name: "fix",
		Flags: []FlagSpec{
			{Name: "--limit", TakesValue: true},
			{Name: "--json"},
			{Name: "--scope", TakesValue: true},
		},
	},
	{
		Name: "forget",
		Flags: []FlagSpec{
			{Name: "--list"},
			{Name: "--dry-run"},
			{Name: "--all-matches"},
			{Name: "--session", TakesValue: true},
			{Name: "--sessions-from", TakesValue: true},
			{Name: "--project", TakesValue: true},
			{Name: "--before", TakesValue: true},
			{Name: "--unforget", TakesValue: true},
			{Name: "--defer-rebuild"},
			{Name: "--json"},
		},
	},
	{
		Name: "handoff",
		Flags: []FlagSpec{
			{Name: "--to", TakesValue: true},
			{Name: "--project", TakesValue: true},
			{Name: "--harness", TakesValue: true},
			{Name: "--exec"},
			{Name: "--json"},
			{Name: "--scope", TakesValue: true},
		},
	},
	{Name: "help", HelpHidden: true},
	{Name: "hook-antigravity"},
	{Name: "hook-codewhale", HelpHidden: true},
	{
		Name:       "hook-context",
		HelpHidden: true,
		Flags: []FlagSpec{
			{Name: "--plain"},
			{Name: "--once"},
			{Name: "--strict"},
			{Name: "--copilot"},
			{Name: "--notes"},
			{Name: "--junie"},
			{Name: "--mcode"},
		},
	},
	{Name: "hook-embed", HelpHidden: true},
	{
		Name: "hook-ext",
		Flags: []FlagSpec{
			{Name: "--host", TakesValue: true},
			{Name: "--op", TakesValue: true},
		},
	},
	{Name: "hook-goose", HelpHidden: true},
	{Name: "hook-goose-prompt", HelpHidden: true},
	{Name: "hook-mcp-call", HelpHidden: true},
	{Name: "hook-plan"},
	{Name: "hook-precompact", HelpHidden: true},
	{
		Name: "hook-prompt",
		Flags: []FlagSpec{
			{Name: "--plain"},
			{Name: "--copilot"},
			{Name: "--strict"},
			{Name: "--junie"},
			{Name: "--mcode"},
		},
	},
	{Name: "hook-refresh", HelpHidden: true},
	{
		Name:       "hook-session-end",
		HelpHidden: true,
		Flags: []FlagSpec{
			{Name: "--json"},
		},
	},
	{Name: "hook-stop", HelpHidden: true},
	{Name: "hook-team-sync", HelpHidden: true},
	{
		Name: "hook-tool",
		Flags: []FlagSpec{
			{Name: "--plain"},
			{Name: "--copilot"},
			{Name: "--crush"},
			{Name: "--junie"},
			{Name: "--mcode"},
		},
	},
	{
		Name: "hook-tool-after",
		Flags: []FlagSpec{
			{Name: "--plain"},
			{Name: "--copilot"},
			{Name: "--mcode"},
		},
	},
	{
		Name: "how",
		Flags: []FlagSpec{
			{Name: "--project", TakesValue: true},
			{Name: "--all-projects"},
			{Name: "--limit", TakesValue: true},
			{Name: "--json"},
			{Name: "--scope", TakesValue: true},
		},
	},
	{
		Name: "index",
		Flags: []FlagSpec{
			{Name: "--rebuild"},
			{Name: "--quiet"},
			{Name: "--allow-partial"},
		},
	},
	{
		Name: "init",
		Flags: []FlagSpec{
			{Name: "--encrypted"},
			{Name: "--passphrase-stdin"},
			{Name: "--auto-lock", TakesValue: true},
		},
	},
	{
		Name: "install",
		Flags: []FlagSpec{
			{Name: "--all"},
			{Name: "--auto"},
			{Name: "--no-guidance"},
			{Name: "--no-index"},
			{Name: "--no-mcp"},
			{Name: "--no-hook", TakesValue: true},
			{Name: "--force"},
			{Name: "--dry-run"},
		},
	},
	{
		Name: "last",
		Flags: []FlagSpec{
			{Name: "--json"},
			{Name: "--project", TakesValue: true},
			{Name: "--harness", TakesValue: true},
			{Name: "--from", TakesValue: true},
			{Name: "--since", TakesValue: true},
			{Name: "--role", TakesValue: true},
		},
	},
	{
		Name: "lock",
		Flags: []FlagSpec{
			{Name: "--passphrase-stdin"},
		},
	},
	{
		Name: "log",
		Flags: []FlagSpec{
			{Name: "--json"},
			{Name: "--jsonl"},
			{Name: "--last"},
		},
	},
	{
		Name: "mcp",
		Flags: []FlagSpec{
			{Name: "--context-search"},
			{Name: "--http", TakesValue: true},
			{Name: "--unix-socket", TakesValue: true},
			{Name: "--connect", TakesValue: true},
		},
	},
	{
		Name: "orient",
		Flags: []FlagSpec{
			{Name: "--since", TakesValue: true},
			{Name: "--project", TakesValue: true},
			{Name: "--limit", TakesValue: true},
			{Name: "--json"},
			{Name: "--scope", TakesValue: true},
		},
	},
	{Name: "reasonix-ext", HelpHidden: true, CompletionHidden: true},
	{
		Name: "recall",
		Flags: []FlagSpec{
			{Name: "--project", TakesValue: true},
			{Name: "--harness", TakesValue: true},
			{Name: "--limit", TakesValue: true},
			{Name: "--offset", TakesValue: true},
			{Name: "--scope", TakesValue: true},
		},
	},
	{
		Name: "remember",
		Flags: []FlagSpec{
			{Name: "--project", TakesValue: true},
			{Name: "--tag", TakesValue: true},
			{Name: "--scope", TakesValue: true},
			{Name: "--kind", TakesValue: true},
			{Name: "--topic", TakesValue: true},
			{Name: "--body", TakesValue: true},
			{Name: "--team", TakesValue: true},
		},
	},
	{
		Name: "restore",
		Flags: []FlagSpec{
			{Name: "--force"},
			{Name: "--span", TakesValue: true},
			{Name: "--out", Short: "-o", TakesValue: true},
			{Name: "--all"},
		},
	},
	{
		Name: "resume",
		Flags: []FlagSpec{
			{Name: "--write-back"},
			{Name: "--exec"},
			{Name: "--app"},
		},
	},
	{
		Name: "review",
		Flags: []FlagSpec{
			{Name: "--json"},
			{Name: "--harness", TakesValue: true},
			{Name: "--project", TakesValue: true},
			{Name: "--limit", TakesValue: true},
			{Name: "--scope", TakesValue: true},
		},
	},
	{
		Name: "rules",
		SubcommandFlags: []FlagSpec{
			{Name: "--json"},
			{Name: "--limit", TakesValue: true},
			{Name: "--since", TakesValue: true},
			{Name: "--project", TakesValue: true},
			{Name: "--target", TakesValue: true},
			{Name: "--text", TakesValue: true},
			{Name: "--dry-run"},
		},
	},
	{
		Name: "search",
		Flags: []FlagSpec{
			{Name: "--json"},
			{Name: "--re"},
			{Name: "--all"},
			{Name: "--no-embed"},
			{Name: "--rebuild"},
			{Name: "--harness", TakesValue: true},
			{Name: "--project", TakesValue: true},
			{Name: "--since", TakesValue: true},
			{Name: "--role", TakesValue: true},
			{Name: "--limit", TakesValue: true},
			{Name: "--session", TakesValue: true},
			{Name: "--sort", TakesValue: true},
			{Name: "--scope", TakesValue: true},
		},
	},
	{
		Name: "secrets",
		Flags: []FlagSpec{
			{Name: "--limit", TakesValue: true},
			{Name: "--json"},
			{Name: "--scrub"},
			{Name: "--dry-run"},
		},
	},
	{
		Name: "show",
		Flags: []FlagSpec{
			{Name: "--json"},
			{Name: "--harness", TakesValue: true},
			{Name: "--offset", TakesValue: true},
			{Name: "--limit", TakesValue: true},
		},
	},
	{
		Name: "stats",
		Flags: []FlagSpec{
			{Name: "--json"},
			{Name: "--redaction"},
			{Name: "--no-index"},
			{Name: "--harness", TakesValue: true},
			{Name: "--project", TakesValue: true},
			{Name: "--since", TakesValue: true},
			{Name: "--role", TakesValue: true},
		},
	},
	{Name: "statusline"},
	{
		Name: "sync",
		Flags: []FlagSpec{
			{Name: "--full"},
		},
		SubcommandFlags: []FlagSpec{
			{Name: "--include-imported"},
			{Name: "--peer", TakesValue: true},
			{Name: "--defer-watermark"},
			{Name: "--pull"},
			{Name: "--both"},
		},
	},
	{Name: "sync-timer", HelpHidden: true, CompletionHidden: true},
	{
		Name: "team",
		Flags: []FlagSpec{
			{Name: "--json"},
			{Name: "--framed"},
		},
		SubcommandFlags: []FlagSpec{
			{Name: "--team", TakesValue: true},
			{Name: "--remote", TakesValue: true},
			{Name: "--bare", TakesValue: true},
			{Name: "--name", TakesValue: true},
			{Name: "--mode", TakesValue: true},
			{Name: "--member", TakesValue: true},
			{Name: "--offline"},
			{Name: "--no-push"},
			{Name: "--dry-run"},
			{Name: "--all"},
			{Name: "--pull"},
			{Name: "--project", TakesValue: true},
			{Name: "--kind", TakesValue: true},
			{Name: "--summary", TakesValue: true},
			{Name: "--topic", TakesValue: true},
			{Name: "--body", TakesValue: true},
			{Name: "--include-unverified"},
			{Name: "--verified-only"},
			{Name: "--limit", TakesValue: true},
			{Name: "--re"},
			{Name: "--reason", TakesValue: true},
			{Name: "--purge"},
		},
	},
	{
		Name: "uninstall",
		Flags: []FlagSpec{
			{Name: "--all"},
			{Name: "--auto"},
			{Name: "--no-guidance"},
		},
	},
	{
		Name: "unlock",
		Flags: []FlagSpec{
			{Name: "--passphrase-stdin"},
		},
	},
	{
		Name: "update",
		Flags: []FlagSpec{
			{Name: "--force"},
			{Name: "--refresh-plugins"},
		},
	},
	{Name: "version"},
}

// primaryFlagOwners fixes the message label for flags shared across several commands
// so bare-search hints point at the command most callers actually meant.
var primaryFlagOwners = map[string]string{
	"--offset":             "show",
	"--span":               "restore",
	"--out":                "restore",
	"--force":              "restore",
	"--tag":                "remember",
	"--deep":               "doctor",
	"--offline":            "doctor",
	"--dry-run":            "forget",
	"--all-matches":        "forget",
	"--list":               "forget",
	"--unforget":           "forget",
	"--before":             "forget",
	"--sessions-from":      "forget",
	"--defer-rebuild":      "forget",
	"--to":                 "handoff",
	"--exec":               "resume",
	"--write-back":         "resume",
	"--app":                "resume",
	"--plain":              "hook-prompt",
	"--crush":              "hook-tool",
	"--junie":              "hook-prompt",
	"--no-index":           "stats",
	"--attribution":        "blame",
	"--all-projects":       "how",
	"--scrub":              "secrets",
	"--yes":                "delete",
	"--quiet":              "index",
	"--context-search":     "mcp",
	"--http":               "mcp",
	"--unix-socket":        "mcp",
	"--connect":            "mcp",
	"--secrets":            "doctor",
	"--fail-on-secrets":    "doctor",
	"--sources":            "doctor",
	"--verify":             "doctor",
	"--encrypted":          "init",
	"--passphrase-stdin":   "unlock",
	"--auto-lock":          "init",
	"--team":               "team",
	"--remote":             "team",
	"--bare":               "team",
	"--name":               "team",
	"--mode":               "team",
	"--member":             "team",
	"--no-push":            "team",
	"--kind":               "team",
	"--include-unverified": "team",
	"--verified-only":      "team",
	"--reason":             "team",
	"--purge":              "team",
	"--summary":            "team",
	"--topic":              "remember",
	"--body":               "remember",
}

func commandSpecFor(name string) (CommandSpec, bool) {
	for _, spec := range commandSpecs {
		if spec.Name == name {
			return spec, true
		}
	}
	return CommandSpec{}, false
}

func buildFlagsOfOtherCommands() map[string]string {
	out := make(map[string]string, len(primaryFlagOwners))
	maps.Copy(out, primaryFlagOwners)
	inSearch := make(map[string]bool, len(searchFlags))
	for _, f := range searchFlags {
		inSearch[f] = true
	}
	for _, spec := range commandSpecs {
		if spec.Name == "search" {
			continue
		}
		for _, f := range slices.Concat(spec.Flags, spec.SubcommandFlags) {
			if !strings.HasPrefix(f.Name, "--") {
				continue
			}
			if inSearch[f.Name] || out[f.Name] != "" {
				continue
			}
			out[f.Name] = spec.Name
		}
	}
	return out
}

func buildSearchValueFlags() map[string]bool {
	out := make(map[string]bool)
	spec, ok := commandSpecFor("search")
	if !ok {
		return out
	}
	for _, f := range spec.ValueFlagNames() {
		out[f] = true
	}
	return out
}

func buildCompletionHiddenCommands() map[string]bool {
	out := make(map[string]bool)
	for _, spec := range commandSpecs {
		if spec.CompletionHidden {
			out[spec.Name] = true
		}
	}
	return out
}

func buildHelpHiddenCommands() map[string]bool {
	out := make(map[string]bool)
	for _, spec := range commandSpecs {
		if spec.HelpHidden {
			out[spec.Name] = true
		}
	}
	return out
}

func registryCompletionCommands() []string {
	var out []string
	for _, spec := range commandSpecs {
		if strings.HasPrefix(spec.Name, "hook-") || spec.CompletionHidden {
			continue
		}
		out = append(out, spec.Name)
	}
	slices.Sort(out)
	return out
}

type mcpRecallArgs struct {
	Query   string          `json:"query"`
	Harness string          `json:"harness"`
	Project string          `json:"project"`
	Scope   string          `json:"scope"`
	Limit   json.RawMessage `json:"limit"`
	Offset  json.RawMessage `json:"offset"`
}

type mcpContextArgs struct {
	Query   string `json:"query"`
	Harness string `json:"harness"`
	Project string `json:"project"`
	Scope   string `json:"scope"`
}

type mcpBlameArgs struct {
	Path    string    `json:"path"`
	Harness string    `json:"harness"`
	Project string    `json:"project"`
	Scope   string    `json:"scope"`
	Since   string    `json:"since"`
	Limit   mcpNumber `json:"limit"`
	All     bool      `json:"all"`
}

type mcpFixArgs struct {
	Error string    `json:"error"`
	Scope string    `json:"scope"`
	Limit mcpNumber `json:"limit"`
}

type mcpHowArgs struct {
	What    string    `json:"what"`
	Project string    `json:"project"`
	Scope   string    `json:"scope"`
	Limit   mcpNumber `json:"limit"`
}

type mcpOrientArgs struct {
	Since     string    `json:"since"`
	Project   string    `json:"project"`
	Scope     string    `json:"scope"`
	Limit     mcpNumber `json:"limit"`
	SessionID string    `json:"session_id"`
	CWD       string    `json:"cwd"`
}

type mcpRememberArgs struct {
	Text    string   `json:"text"`
	Project string   `json:"project"`
	Tags    []string `json:"tags"`
	Scope   string   `json:"scope"`
	Kind    string   `json:"kind"`
	Topic   string   `json:"topic"`
	Body    string   `json:"body"`
	Team    string   `json:"team"`
}

type mcpHandoffArgs struct {
	Session string `json:"session"`
	Harness string `json:"harness"`
	Project string `json:"project"`
	Scope   string `json:"scope"`
}

type mcpReviewArgs struct {
	Rev     string    `json:"rev"`
	Harness string    `json:"harness"`
	Project string    `json:"project"`
	Scope   string    `json:"scope"`
	Limit   mcpNumber `json:"limit"`
}

// mcpModeSpec is the single metadata record for each mode exposed on the MCP `deja` tool.
type mcpModeSpec struct {
	Mode           string
	Target         string
	Aliases        []string
	Summary        string
	QField         string
	AcceptsProject bool
	AcceptsHarness bool
	AcceptsLimit   bool
	IsWrite        bool
	ArgsType       reflect.Type
}

var mcpModeSpecs = []mcpModeSpec{
	{
		Mode:           "recall",
		Target:         "recall",
		Aliases:        []string{"search"},
		Summary:        "search past sessions (1-3 exact terms: path, error, flag, identifier).",
		QField:         "query",
		AcceptsProject: true,
		AcceptsHarness: true,
		AcceptsLimit:   true,
		ArgsType:       reflect.TypeFor[mcpRecallArgs](),
	},
	{
		Mode:           "context",
		Target:         "recall_context",
		Aliases:        []string{"digest", "recall_context"},
		Summary:        "digest by id or terms.",
		QField:         "query",
		AcceptsProject: true,
		AcceptsHarness: true,
		ArgsType:       reflect.TypeFor[mcpContextArgs](),
	},
	{
		Mode:           "show",
		Target:         "show",
		Summary:        "page messages by harness and exact id in q. Optional role.",
		QField:         "session",
		AcceptsProject: true,
		AcceptsHarness: true,
		AcceptsLimit:   true,
		ArgsType:       reflect.TypeFor[mcpShowArgs](),
	},
	{
		Mode:           "blame",
		Target:         "blame",
		Summary:        "why a file, path:line or commit/range changed.",
		QField:         "path",
		AcceptsProject: true,
		AcceptsHarness: true,
		AcceptsLimit:   true,
		ArgsType:       reflect.TypeFor[mcpBlameArgs](),
	},
	{
		Mode:         "fix",
		Target:       "fix",
		Summary:      "what this machine ran after a failing output (pass verbatim).",
		QField:       "error",
		AcceptsLimit: true,
		ArgsType:     reflect.TypeFor[mcpFixArgs](),
	},
	{
		Mode:           "how",
		Target:         "how",
		Summary:        "commands and flags run here.",
		QField:         "what",
		AcceptsProject: true,
		AcceptsLimit:   true,
		ArgsType:       reflect.TypeFor[mcpHowArgs](),
	},
	{
		Mode:           "orient",
		Target:         "orient",
		Summary:        "commands, files, errors (since: 7d).",
		AcceptsProject: true,
		AcceptsLimit:   true,
		ArgsType:       reflect.TypeFor[mcpOrientArgs](),
	},
	{
		Mode:           "remember",
		Target:         "remember",
		Summary:        "store one user-corrected choice or non-obvious gotcha.",
		QField:         "text",
		AcceptsProject: true,
		IsWrite:        true,
		ArgsType:       reflect.TypeFor[mcpRememberArgs](),
	},
	{
		Mode:           "handoff",
		Target:         "handoff",
		Summary:        "resume or continue session work (q: id/harness, or omit for current project).",
		QField:         "session",
		AcceptsProject: true,
		AcceptsHarness: true,
		ArgsType:       reflect.TypeFor[mcpHandoffArgs](),
	},
	{
		Mode:           "review",
		Target:         "review",
		Summary:        "notes/sessions for changed files (q: rev/range).",
		QField:         "rev",
		AcceptsProject: true,
		AcceptsHarness: true,
		AcceptsLimit:   true,
		ArgsType:       reflect.TypeFor[mcpReviewArgs](),
	},
}

func declaredModeNames() []string {
	out := make([]string, len(mcpModeSpecs))
	for i, m := range mcpModeSpecs {
		out[i] = m.Mode
	}
	return out
}

func buildDispatcherModes() map[string]string {
	out := make(map[string]string, len(mcpModeSpecs)+4)
	for _, m := range mcpModeSpecs {
		out[m.Mode] = m.Target
		for _, alias := range m.Aliases {
			out[alias] = m.Target
		}
	}
	return out
}

func buildQField() map[string]string {
	out := make(map[string]string, len(mcpModeSpecs))
	for _, m := range mcpModeSpecs {
		out[m.Target] = m.QField
	}
	return out
}

func isMCPReadTarget(name string) bool {
	if name == "context_search" {
		return true
	}
	for _, m := range mcpModeSpecs {
		if m.Target == name {
			return !m.IsWrite
		}
	}
	return false
}
