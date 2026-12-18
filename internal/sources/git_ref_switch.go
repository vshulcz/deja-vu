package sources

import (
	"path"
	"strings"
)

// RefSwitchKind classifies whether a shell command can change HEAD in the target
// repository and whether other statements follow the switch in the same shell
// invocation.
type RefSwitchKind int

// RefSwitchKind values distinguish non-switches, standalone switches, and
// compound chains where a switch is followed by another statement.
const (
	RefSwitchNone RefSwitchKind = iota
	RefSwitchStandalone
	RefSwitchCompound
)

// IsRefSwitchCommand reports whether a shell command invokes git switch or git
// checkout in a form that can change HEAD in the current repository.
func IsRefSwitchCommand(cmd string) bool {
	return ClassifyRefSwitchInDir(cmd, "") != RefSwitchNone
}

// ClassifyRefSwitchInDir classifies whether cmd invokes git switch or git
// checkout against the repository at cwd (lexically normalized, without
// touching the filesystem). If another statement follows the switch in the same
// invocation or inside an unwrapped shell -c wrapper, it returns
// RefSwitchCompound so callers never rely on a trailing command's non-zero exit
// code to restore the prior branch.
func ClassifyRefSwitchInDir(cmd, cwd string) RefSwitchKind {
	repoDir := normalizeLexicalPath(cwd)
	if repoDir == "" {
		repoDir = "."
	}
	return classifyRefSwitchWithState(cmd, repoDir, repoDir, false, 0)
}

func classifyRefSwitchInDirs(cmd, repoDir, runDir string) RefSwitchKind {
	normRepo := normalizeLexicalPath(repoDir)
	if normRepo == "" {
		normRepo = "."
	}
	normRun := normalizeLexicalPath(runDir)
	if normRun == "" {
		normRun = normRepo
	}
	return classifyRefSwitchWithState(cmd, normRepo, normRun, false, 0)
}

type dirState struct {
	dir     string
	unknown bool
}

func classifyRefSwitchWithState(cmd, repoDir, curDir string, dirUnknown bool, depth int) RefSwitchKind {
	if strings.TrimSpace(cmd) == "" {
		return RefSwitchNone
	}
	stmts := splitShellStatements(cmd)
	var stack []dirState
	for idx, stmt := range stmts {
		tokens := tokenizeShellStatement(stmt)
		if len(tokens) == 0 {
			continue
		}
		if handled, nextDir, nextUnknown := stepShellDirBuiltin(tokens, curDir, dirUnknown, &stack); handled {
			curDir = nextDir
			dirUnknown = nextUnknown
			continue
		}
		if depth == 0 {
			if body, ok := unwrapShellWrapper(tokens); ok {
				inner := classifyRefSwitchWithState(body, repoDir, curDir, dirUnknown, depth+1)
				if inner != RefSwitchNone {
					if idx+1 < len(stmts) {
						return RefSwitchCompound
					}
					return inner
				}
				continue
			}
		}
		if isGitRefSwitchTokensInDir(tokens, repoDir, curDir, dirUnknown) {
			if idx+1 < len(stmts) {
				return RefSwitchCompound
			}
			return RefSwitchStandalone
		}
	}
	return RefSwitchNone
}

func stepShellDirBuiltin(tokens []string, curDir string, dirUnknown bool, stack *[]dirState) (bool, string, bool) {
	if len(tokens) == 0 {
		return false, curDir, dirUnknown
	}
	switch tokens[0] {
	case "cd":
		args := tokens[1:]
		if len(args) > 0 && args[0] == "--" {
			args = args[1:]
		}
		if len(args) == 0 || dirUnknown {
			return true, "", true
		}
		next, ok := resolveLexicalDir(curDir, args[0])
		return true, next, !ok
	case "pushd":
		*stack = append(*stack, dirState{dir: curDir, unknown: dirUnknown})
		args := tokens[1:]
		if len(args) > 0 && args[0] == "--" {
			args = args[1:]
		}
		if len(args) == 0 || dirUnknown {
			return true, "", true
		}
		next, ok := resolveLexicalDir(curDir, args[0])
		return true, next, !ok
	case "popd":
		if len(*stack) == 0 {
			return true, "", true
		}
		top := (*stack)[len(*stack)-1]
		*stack = (*stack)[:len(*stack)-1]
		return true, top.dir, top.unknown
	default:
		return false, curDir, dirUnknown
	}
}

func normalizeLexicalPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = strings.ReplaceAll(p, `\`, "/")
	if len(p) >= 2 && p[1] == ':' && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) {
		// Windows drive-letter paths are lexically case-insensitive.
		p = strings.ToLower(p)
		if len(p) == 2 {
			return p
		}
		cleaned := path.Clean(p)
		if len(cleaned) == 2 && cleaned[1] == ':' {
			return cleaned + "/"
		}
		return cleaned
	}
	return path.Clean(p)
}

func isLexicalAbs(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && p[2] == '/' && p[0] >= 'a' && p[0] <= 'z'
}

func resolveLexicalDir(base, target string) (string, bool) {
	t := strings.TrimSpace(target)
	if t == "" || strings.HasPrefix(t, "~") || strings.Contains(t, "$") || t == "-" {
		return "", false
	}
	normTarget := normalizeLexicalPath(t)
	if isLexicalAbs(normTarget) {
		return normTarget, true
	}
	// Reject Windows drive-relative paths such as C:sub.
	if len(normTarget) >= 2 && normTarget[1] == ':' {
		return "", false
	}
	if base == "" {
		base = "."
	}
	return normalizeLexicalPath(base + "/" + normTarget), true
}

func splitShellStatements(cmd string) []string {
	var out []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false

	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}

	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' && !inSingle {
			cur.WriteByte(c)
			escaped = true
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			cur.WriteByte(c)
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			cur.WriteByte(c)
			continue
		}
		if !inSingle && !inDouble {
			switch c {
			case '\n', '\r', ';':
				flush()
				continue
			case '&':
				if i+1 < len(cmd) && cmd[i+1] == '&' {
					flush()
					i++
					continue
				}
			case '|':
				flush()
				if i+1 < len(cmd) && cmd[i+1] == '|' {
					i++
				}
				continue
			}
		}
		cur.WriteByte(c)
	}
	flush()
	return out
}

func tokenizeShellStatement(stmt string) []string {
	var tokens []string
	var cur strings.Builder
	inToken := false
	inSingle := false
	inDouble := false
	escaped := false

	flush := func() {
		if inToken {
			tokens = append(tokens, cur.String())
			cur.Reset()
			inToken = false
		}
	}

	for i := range len(stmt) {
		c := stmt[i]
		if escaped {
			cur.WriteByte(c)
			inToken = true
			escaped = false
			continue
		}
		if c == '\\' && !inSingle {
			inToken = true
			escaped = true
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			inToken = true
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			inToken = true
			continue
		}
		if !inSingle && !inDouble && (c == ' ' || c == '\t') {
			flush()
			continue
		}
		cur.WriteByte(c)
		inToken = true
	}
	flush()
	return tokens
}

func isShellAssignment(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i := range eq {
		c := tok[i]
		valid := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_' || (i > 0 && c >= '0' && c <= '9')
		if !valid {
			return false
		}
	}
	return true
}

func skipCommandPrefixes(tokens []string) int {
	i := 0
	for i < len(tokens) {
		tok := tokens[i]
		if isShellAssignment(tok) {
			i++
			continue
		}
		switch tok {
		case "command", "env", "sudo", "rtk":
			i++
			continue
		}
		break
	}
	return i
}

func unwrapShellWrapper(tokens []string) (string, bool) {
	i := skipCommandPrefixes(tokens)
	if i >= len(tokens) {
		return "", false
	}
	base := strings.ToLower(path.Base(strings.ReplaceAll(tokens[i], `\`, "/")))
	switch base {
	case "bash", "sh", "zsh", "bash.exe", "sh.exe", "zsh.exe":
	default:
		return "", false
	}
	j := i + 1
	sawC := false
	for j < len(tokens) && !sawC {
		switch tokens[j] {
		case "-c", "-lc", "-cl", "-ec", "-ce":
			sawC = true
		case "-l", "-e":
		default:
			return "", false
		}
		j++
	}
	if !sawC || j != len(tokens)-1 {
		return "", false
	}
	body := tokens[j]
	if strings.TrimSpace(body) == "" || strings.Contains(body, "`") || strings.Contains(body, "$(") {
		return "", false
	}
	return body, true
}

func isGitRefSwitchTokensInDir(tokens []string, repoDir, curDir string, dirUnknown bool) bool {
	i := skipCommandPrefixes(tokens)
	if i >= len(tokens) {
		return false
	}
	base := strings.ToLower(path.Base(strings.ReplaceAll(tokens[i], `\`, "/")))
	if base != "git" && base != "git.exe" {
		return false
	}
	i++

	effectiveDir := curDir
	effectiveUnknown := dirUnknown
	subcmdIdx := -1
	for i < len(tokens) {
		tok := tokens[i]
		if tok == "--git-dir" || tok == "--work-tree" ||
			strings.HasPrefix(tok, "--git-dir=") || strings.HasPrefix(tok, "--work-tree=") {
			return false
		}
		if tok == "-C" || (strings.HasPrefix(tok, "-C") && len(tok) > 2) {
			var dirArg string
			if tok == "-C" {
				if i+1 >= len(tokens) {
					return false
				}
				dirArg = tokens[i+1]
				i += 2
			} else {
				dirArg = tok[2:]
				i++
			}
			normArg := normalizeLexicalPath(dirArg)
			if isLexicalAbs(normArg) {
				effectiveDir = normArg
				effectiveUnknown = false
				continue
			}
			if effectiveUnknown {
				return false
			}
			next, ok := resolveLexicalDir(effectiveDir, dirArg)
			if !ok {
				return false
			}
			effectiveDir = next
			continue
		}
		if tok == "-c" || tok == "--namespace" || tok == "--config-env" || tok == "--exec-path" {
			i += 2
			continue
		}
		if strings.HasPrefix(tok, "-c") && len(tok) > 2 {
			i++
			continue
		}
		if strings.HasPrefix(tok, "-") {
			i++
			continue
		}
		subcmdIdx = i
		break
	}
	if subcmdIdx < 0 || effectiveUnknown || effectiveDir != repoDir {
		return false
	}

	subcmd := tokens[subcmdIdx]
	args := stripShellRedirections(tokens[subcmdIdx+1:])
	switch subcmd {
	case "switch":
		return isGitSwitchArgs(args)
	case "checkout":
		return isGitCheckoutArgs(args)
	default:
		return false
	}
}

func stripShellRedirections(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == ">" || tok == ">>" || tok == "1>" || tok == "1>>" || tok == "2>" || tok == "2>>" || tok == "&>" || tok == "&>>" || tok == "<" {
			i++
			continue
		}
		if strings.HasPrefix(tok, "2>&") || strings.HasPrefix(tok, "1>&") ||
			strings.HasPrefix(tok, ">") || strings.HasPrefix(tok, "2>") || strings.HasPrefix(tok, "1>") || strings.HasPrefix(tok, "&>") {
			continue
		}
		out = append(out, tok)
	}
	return out
}

func isGitSwitchArgs(args []string) bool {
	hasTarget := false
	for _, a := range args {
		if a == "-h" || a == "--help" {
			return false
		}
		if a == "-" || a == "-d" || a == "--detach" || a == "-c" || a == "-C" ||
			a == "--create" || a == "--force-create" || !strings.HasPrefix(a, "-") {
			hasTarget = true
		}
	}
	return hasTarget
}

func isGitCheckoutArgs(args []string) bool {
	var positionals []string
	hasSwitchFlag := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "-h", "--help", "-p", "--patch", "--ours", "--theirs":
			return false
		case "--":
			// Pathspecs after `--` (`git checkout -- file`, `git checkout HEAD -- file`)
			// restore files without switching HEAD; trailing `--` with 0 args after it
			// leaves a single ref positional (`git checkout main --`) as a ref switch.
			if i+1 < len(args) {
				return false
			}
			i = len(args)
		case "-b", "-B", "--orphan", "-d", "--detach", "-t", "--track":
			hasSwitchFlag = true
		case "-U", "--unified", "--conflict", "--pathspec-from-file":
			i++
			continue
		case "-q", "--quiet", "-f", "--force", "-m", "--merge",
			"--guess", "--no-guess", "--progress", "--no-progress",
			"--recurse-submodules", "--no-recurse-submodules",
			"--overlay", "--no-overlay", "--ignore-skip-worktree-bits",
			"--ignore-other-worktrees", "--pathspec-file-nul", "-l":
			continue
		default:
			if strings.HasPrefix(a, "-") && a != "-" {
				if strings.HasPrefix(a, "--unified=") || strings.HasPrefix(a, "--conflict=") || strings.HasPrefix(a, "--pathspec-from-file=") {
					continue
				}
				// Combined short flags like -qb or -qd create/detach a branch.
				if !strings.HasPrefix(a, "--") && strings.ContainsAny(a[1:], "bBd") {
					hasSwitchFlag = true
				}
				continue
			}
			positionals = append(positionals, a)
		}
	}
	if hasSwitchFlag {
		return true
	}
	if len(positionals) != 1 {
		return false
	}
	target := positionals[0]
	if target == "." || target == ".." ||
		strings.HasPrefix(target, "./") || strings.HasPrefix(target, "../") || strings.HasPrefix(target, "/") {
		return false
	}
	return true
}
