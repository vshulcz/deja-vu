package sources

import (
	"bytes"
	"encoding/json"
	"path"
	"slices"
	"sort"
	"strings"
)

// codexChanges reads a Codex rollout's edits from the patches it applied.
// Codex edits files through apply_patch, a tool call whose input is the patch
// text; older builds passed the same text as an argument of a shell call, so
// the patch is taken from whichever string field of the call carries it.
func codexChanges(file string) []Change {
	var out []Change
	cwd, metaSeen := "", false
	failed := map[string]bool{}
	structRevert := map[string][]string{}
	structTest := map[string]int{}
	applyTestResult := func(endIdx int, failedTest bool) {
		limit := min(endIdx, len(out))
		for i := range limit {
			out[i].TestFailed = failedTest
		}
	}
	_ = scanJSONLBytes(file, 0, func(line []byte) {
		if !bytes.Contains(line, []byte("Begin Patch")) &&
			(len(out) == 0 || (!bytes.Contains(line, []byte(`_call_output"`)) && !bytes.Contains(line, []byte(`_call"`)))) &&
			!bytes.Contains(line, []byte(`"cwd"`)) {
			return
		}
		var v struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(line, &v) != nil {
			return
		}
		switch v.Type {
		case "session_meta", "turn_context":
			// A fork copies the history it branched from, its parent's
			// session_meta included; the file's own is the first (#3933).
			if v.Type == "session_meta" {
				if metaSeen {
					return
				}
				metaSeen = true
			}
			var p struct {
				Cwd string `json:"cwd"`
			}
			if json.Unmarshal(v.Payload, &p) == nil && p.Cwd != "" {
				cwd = p.Cwd
			}
		case "response_item":
			if bytes.Contains(v.Payload, []byte(`_call_output"`)) {
				var o struct {
					Type   string `json:"type"`
					CallID string `json:"call_id"`
					Output any    `json:"output"`
				}
				if json.Unmarshal(v.Payload, &o) == nil && o.CallID != "" {
					callFail := codexCallFailed(o.Output)
					if callFail {
						failed[o.CallID] = true
					}
					if rps, ok := structRevert[o.CallID]; ok {
						delete(structRevert, o.CallID)
						if !callFail {
							for _, rp := range rps {
								out = append(out, Change{Path: cleanRepoPath(relTo(cwd, rp)), Reverted: true})
							}
						}
					}
					if endIdx, ok := structTest[o.CallID]; ok {
						delete(structTest, o.CallID)
						applyTestResult(endIdx, callFail || testOutputFailed(codexOutputText(o.Output)))
					}
				}
				return
			}
			var p map[string]any
			if json.Unmarshal(v.Payload, &p) != nil {
				return
			}
			switch p["type"] {
			case "custom_tool_call", "function_call", "local_shell_call":
			default:
				return
			}
			call, _ := p["call_id"].(string)
			if bytes.Contains(v.Payload, []byte("Begin Patch")) {
				seen := map[string]bool{}
				for _, patch := range patchTexts(p, 0) {
					if seen[patch] {
						continue
					}
					seen[patch] = true
					for _, c := range parseApplyPatch(patch) {
						c.Path = cleanRepoPath(relTo(cwd, c.Path))
						c.call = call
						out = append(out, c)
					}
				}
			}
			if call != "" && len(out) > 0 {
				if cmd := codexShellCommand(p); cmd != "" {
					if rps := parseShellRevert(cmd); len(rps) > 0 {
						structRevert[call] = rps
					}
					if isTestCommand(cmd) {
						structTest[call] = len(out)
					}
				}
			}
		}
	})
	return finalizeSessionPaths(withoutFailed(out, failed))
}

func codexOutputText(out any) string {
	if text, ok := out.(string); ok {
		return text
	}
	b, err := json.Marshal(out)
	if err != nil {
		return ""
	}
	return string(b)
}

func codexShellCommand(p map[string]any) string {
	typ, _ := p["type"].(string)
	name, _ := p["name"].(string)
	if typ == "function_call" && name != "" && name != "shell" && name != "shell_command" && name != "exec_command" && name != "bash" {
		return ""
	}
	extractCmd := func(m map[string]any) string {
		for _, k := range []string{"command", "cmd"} {
			switch v := m[k].(type) {
			case string:
				if v != "" {
					return v
				}
			case []any:
				var parts []string
				for _, item := range v {
					if s, ok := item.(string); ok && s != "" {
						parts = append(parts, s)
					}
				}
				if len(parts) > 0 {
					// If wrapped like ["bash", "-lc", "cmd"], inspect the inner script too.
					if inner, ok := unwrapShellArgv(parts); ok {
						return inner
					}
					return strings.Join(parts, " ")
				}
			}
		}
		return ""
	}
	if action, ok := p["action"].(map[string]any); ok {
		if cmd := extractCmd(action); cmd != "" {
			return cmd
		}
	}
	if args, ok := p["arguments"].(string); ok {
		var m map[string]any
		if json.Unmarshal([]byte(args), &m) == nil {
			if cmd := extractCmd(m); cmd != "" {
				return cmd
			}
		}
	}
	return extractCmd(p)
}

// unwrapShellArgv returns the script of a shell invocation such as
// ["/bin/zsh", "-lc", "cmd"] or ["pwsh", "-NoProfile", "-Command", "cmd"]. For
// bash, sh and zsh the script is the argument after the -c flag (alone or
// combined, as in -lc); for pwsh and powershell it is everything after
// -c/-Command. Anything else, such as ["bash", "-x", "script.sh"], is not a
// wrapper.
func unwrapShellArgv(parts []string) (string, bool) {
	if len(parts) < 3 {
		return "", false
	}
	bin := strings.ToLower(path.Base(strings.ReplaceAll(parts[0], `\`, "/")))
	bin = strings.TrimSuffix(bin, ".exe")
	switch bin {
	case "bash", "sh", "zsh":
		for i := 1; i < len(parts)-1; i++ {
			a := parts[i]
			if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
				return "", false
			}
			if !strings.HasPrefix(a, "--") && strings.Contains(a, "c") {
				return parts[i+1], true
			}
		}
	case "pwsh", "powershell":
		for i := 1; i < len(parts)-1; i++ {
			a := strings.ToLower(parts[i])
			if a == "-f" || a == "-file" {
				// Everything after -File belongs to the script.
				return "", false
			}
			if a == "-c" || a == "-command" {
				return strings.Join(parts[i+1:], " "), true
			}
		}
	}
	return "", false
}

// codexPatchRejected opens Codex's answer to a patch the person or the approval
// policy turned down: "patch rejected by user", "patch rejected: <reason>".
const codexPatchRejected = "patch rejected"

// codexCallFailed reads a tool call's output for a failure: a nonzero exit
// code, in the text header a custom tool's output starts with or in a shell
// call's JSON metadata, or apply_patch saying it could not apply or was not
// allowed to. An output it cannot read is not taken as a failure.
func codexCallFailed(out any) bool {
	text, _ := out.(string)
	if text == "" {
		if b, err := json.Marshal(out); err == nil {
			text = string(b)
		}
	}
	// The header opens the output; the same words further down are the
	// command's own output, a patch line among them.
	if rest, ok := strings.CutPrefix(strings.TrimSpace(text), "Exit code: "); ok {
		if j := strings.IndexAny(rest, "\n\r"); j >= 0 {
			rest = rest[:j]
		}
		return strings.TrimSpace(rest) != "0"
	}
	var meta struct {
		Metadata struct {
			ExitCode *int `json:"exit_code"`
		} `json:"metadata"`
	}
	if json.Unmarshal([]byte(text), &meta) == nil && meta.Metadata.ExitCode != nil {
		return *meta.Metadata.ExitCode != 0
	}
	return strings.HasPrefix(strings.TrimSpace(text), codexPatchRejected) ||
		strings.Contains(text, "apply_patch verification failed") || strings.Contains(text, "Failed to apply patch")
}

// patchTexts finds the apply_patch texts in a tool call: a string field that
// holds one, or a JSON-encoded arguments string whose fields do.
func patchTexts(v any, depth int) []string {
	if depth > 4 {
		return nil
	}
	var out []string
	switch t := v.(type) {
	case string:
		// An arguments string is JSON first: the patch inside it is escaped.
		if s := strings.TrimSpace(t); strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") {
			var inner any
			if json.Unmarshal([]byte(s), &inner) == nil {
				return patchTexts(inner, depth+1)
			}
		}
		for {
			i := strings.Index(t, "*** Begin Patch")
			if i < 0 {
				break
			}
			body := t[i+len("*** Begin Patch"):]
			j := strings.Index(body, "*** Begin Patch")
			if k := strings.Index(body, "*** End Patch"); k >= 0 && (j < 0 || k < j) {
				j = k
			}
			if j < 0 {
				out = append(out, body)
				break
			}
			out = append(out, body[:j])
			t = body[j:]
		}
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out = append(out, patchTexts(t[k], depth+1)...)
		}
	case []any:
		for _, x := range t {
			out = append(out, patchTexts(x, depth+1)...)
		}
	}
	return out
}

// parseApplyPatch reads Codex's patch format: a file added whole, or a file
// updated by hunks of context, removed and added lines. Each hunk is one
// change from the lines it replaced to the lines it left. A deleted file is
// not a change to read back.
func parseApplyPatch(patch string) []Change {
	var out []Change
	var path string
	var adding, updating bool
	var add, old, fresh []string
	var from string
	moved, wrote, hunk := false, false, false
	// blanks counts bare empty lines not yet known to belong to the hunk: a
	// real blank context line carries a space, so an empty line is a split
	// artifact unless more of the hunk follows it.
	blanks := 0
	flushHunk := func() {
		if updating && hunk && (len(old) > 0 || len(fresh) > 0) && !slices.Equal(old, fresh) {
			out = append(out, Change{Path: path, Old: strings.Join(old, "\n"), New: strings.Join(fresh, "\n")})
			wrote = true
		}
		old, fresh, hunk, blanks = nil, nil, false, 0
	}
	flushFile := func() {
		flushHunk()
		// A rename with no content hunks still moves the file: keep it as a
		// change at the new path, with no text, as a renamed file elsewhere.
		if updating && moved && !wrote && path != from {
			out = append(out, Change{Path: path})
		}
		moved, wrote, from = false, false, ""
		if adding {
			out = append(out, Change{Path: path, New: strings.Join(add, "\n"), Created: true})
		}
		path, adding, updating, add = "", false, false, nil
	}
	for l := range strings.SplitSeq(strings.ReplaceAll(patch, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "*** Add File: "):
			flushFile()
			path, adding = strings.TrimSpace(strings.TrimPrefix(l, "*** Add File: ")), true
		case strings.HasPrefix(l, "*** Update File: "):
			flushFile()
			path, updating = strings.TrimSpace(strings.TrimPrefix(l, "*** Update File: ")), true
			from = path
		case strings.HasPrefix(l, "*** Delete File: "):
			flushFile()
		case strings.HasPrefix(l, "*** Move to: ") && updating:
			if to := strings.TrimSpace(strings.TrimPrefix(l, "*** Move to: ")); to != "" {
				path, moved = to, true
			}
		case l == "*** End Patch":
			flushFile()
		case strings.HasPrefix(l, "*** "):
			// *** Begin Patch, *** End of File and the like carry no text.
		case adding:
			if strings.HasPrefix(l, "+") {
				add = append(add, l[1:])
			}
		case updating && strings.HasPrefix(l, "@@"):
			flushHunk()
			hunk = true
		case updating && l == "":
			if hunk {
				blanks++
			}
		case updating && (strings.HasPrefix(l, "-") || strings.HasPrefix(l, "+") || strings.HasPrefix(l, " ")):
			hunk = true
			for ; blanks > 0; blanks-- {
				old, fresh = append(old, ""), append(fresh, "")
			}
			switch {
			case strings.HasPrefix(l, "-"):
				old = append(old, l[1:])
			case strings.HasPrefix(l, "+"):
				fresh = append(fresh, l[1:])
			case strings.HasPrefix(l, " "):
				old, fresh = append(old, l[1:]), append(fresh, l[1:])
			}
		}
	}
	flushFile()
	return out
}
