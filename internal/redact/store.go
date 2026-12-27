package redact

import "strings"

// storeCommand is a command that hands a value to a secret store. Its arguments
// name the value as anything (`SESSION=…`, `--value …`), so no rule that wants a
// key word beside the value sees it.
type storeCommand struct {
	head  string   // the words that name the command
	flags []string // the value follows one of these
	pairs bool     // the values are in NAME=value words
	only  string   // a word without which the command stores no secret

	// args finds the values where neither a flag nor a pair shows them.
	args func(s string, i int) (values [][2]int, end int)
}

// storeCommands holds the commands behind a word that all of them have, the
// rarest byte of it to look for, and what can follow the word.
var storeCommands = []struct {
	gate     string
	anchor   int
	next     []string
	commands []storeCommand
}{
	{gate: "secret", anchor: 2, next: []string{" set ", "s set ", "smanager ", " generic "}, commands: []storeCommand{
		// `gh secret set NAME --body …`, `az keyvault secret set --name … --value …`
		{head: "secret set ", flags: []string{"--body", "-b", "--value"}},
		{head: "secretsmanager ", flags: []string{"--secret-string"}},
		// `fly secrets set`, `doppler secrets set`, `supabase secrets set`
		{head: "secrets set ", pairs: true},
		{head: "create secret generic ", pairs: true},
	}},
	{gate: "vault kv ", anchor: 6, next: []string{"put ", "patch "}, commands: []storeCommand{
		{head: "vault kv put ", pairs: true},
		{head: "vault kv patch ", pairs: true},
	}},
	{gate: "ssm put-parameter ", anchor: 7, next: []string{""}, commands: []storeCommand{
		{head: "ssm put-parameter ", flags: []string{"--value"}, only: "SecureString"},
	}},
	// The value follows the name of a setting, or the command takes only a token.
	{gate: "config", anchor: 5, next: []string{" set ", "ure set ", " -", " git", " pypi-", " http-", " bearer.", " create ", " update ", " add-"}, commands: []storeCommand{
		{head: "config set ", args: settingValues}, // npm, pnpm, yarn, kubectl, pulumi
		{head: "aws configure set ", args: settingValues},
		{head: "git config ", args: settingValues},
		{head: "poetry config ", args: settingValues},
		{head: "composer config ", args: settingValues},
		{head: "rclone config create ", args: settingValues},
		{head: "rclone config update ", args: settingValues},
		{head: "ngrok config add-authtoken ", args: loginTokens},
	}},
	{gate: "setx ", anchor: 3, next: []string{""}, commands: []storeCommand{
		{head: "setx ", args: settingValues},
	}},
	{gate: " login ", anchor: 3, next: []string{""}, commands: []storeCommand{
		{head: "cargo login ", args: loginTokens},
		{head: "wandb login ", args: loginTokens},
		{head: "vault login ", args: loginTokens},
	}},
}

// fromLiteral is how kubectl takes the pairs.
const fromLiteral = "--from-literal="

// maxQuoted bounds a quoted value over several lines, so that a quote nobody
// closed costs its own line and not the text after it.
const maxQuoted = 4096

// redactStoreCommands masks the values of the commands above, over continued
// lines too.
func redactStoreCommands(s string, p *kindPass) string {
	if !p.on("credential") {
		return s
	}
	for _, group := range storeCommands {
		if !containsAnchored(s, group.gate, group.anchor) || !followed(s, group.gate, group.next) {
			continue
		}
		for _, command := range group.commands {
			s = command.mask(s, p)
		}
	}
	return s
}

// followed reports whether one of next comes right after word somewhere in s.
func followed(s, word string, next []string) bool {
	for {
		_, rest, found := strings.Cut(s, word)
		if !found {
			return false
		}
		for _, n := range next {
			if strings.HasPrefix(rest, n) {
				return true
			}
		}
		s = rest
	}
}

func (c storeCommand) mask(s string, p *kindPass) string {
	var b strings.Builder
	at, n := 0, 0
	for i := 0; ; {
		k := strings.Index(s[i:], c.head)
		if k < 0 {
			break
		}
		k += i
		i = k + len(c.head) - 1 // the space before the first argument
		if wordBefore(s, k) {
			continue
		}
		var values [][2]int
		if c.args != nil {
			values, i = c.args(s, i)
		} else {
			values, i = c.values(s, i)
		}
		for _, v := range values {
			b.WriteString(s[at:v[0]])
			b.WriteString("[redacted:credential]")
			at = v[1]
			n++
		}
	}
	if n == 0 {
		return s
	}
	b.WriteString(s[at:])
	p.add("credential", n)
	return b.String()
}

// values returns where the values to mask are in the command whose arguments
// follow the space at i, and where the command ends.
func (c storeCommand) values(s string, i int) (values [][2]int, end int) {
	add := func(lo, hi int) {
		if lo, hi = unquoted(s, lo, hi); !isStoreReference(s[lo:hi]) {
			values = append(values, [2]int{lo, hi})
		}
	}
	stored := c.only == ""
	isValue := false
	for {
		lo, hi := shellWord(s, i)
		if lo == hi {
			break
		}
		i = hi
		if isValue && s[lo] != '-' {
			add(lo, hi)
			isValue = false
			continue
		}
		if lo, hi = unquoted(s, lo, hi); strings.HasPrefix(s[lo:hi], fromLiteral) {
			lo, hi = unquoted(s, lo+len(fromLiteral), hi)
		}
		word := s[lo:hi]
		stored = stored || strings.HasSuffix(word, c.only)
		name, _, assigned := strings.Cut(word, "=")
		isValue = false
		for _, flag := range c.flags {
			isValue = isValue || name == flag
		}
		if assigned && (isValue || c.pairs && name != "" && name[0] != '-') {
			add(lo+len(name)+1, hi)
			isValue = false
		}
	}
	if !stored {
		values = nil
	}
	return values, i
}

// isStoreReference reports whether v, given to a secret store, only points at the
// secret or stands for one.
func isStoreReference(v string) bool {
	if len(v) < 3 || strings.EqualFold(v, "value") {
		return true
	}
	if v[0] == '{' && strings.Contains(v, `":`) {
		return false // the fields of a secret, as JSON
	}
	// A URL whose password is masked already says more than a marker.
	return notASecretValue(v) || v[0] == '@' || strings.HasPrefix(v, "file") && strings.Contains(v, "://") ||
		strings.Contains(v, Marker) && strings.Contains(v, "://")
}

// shellWord returns the next word of a command line, with its quotes, after the
// space at i. It is empty where the command ends: at a line break, a `;`, a `|`,
// or the quote around the whole command. Quotes and line breaks can carry the
// backslashes of a JSON string.
func shellWord(s string, i int) (lo, hi int) {
	start := i
	for i < len(s) {
		if s[i] == ' ' || s[i] == '\t' {
			i++
			continue
		}
		next := continuedLine(s, i)
		if next == i {
			break
		}
		i = next
	}
	lo = i
	if lo == start {
		return lo, lo
	}
	for i < len(s) && strings.IndexByte(" \t\r\n;|&)`", s[i]) < 0 {
		q := i
		for q < len(s) && s[q] == '\\' {
			q++
		}
		if q == len(s) {
			return lo, q
		}
		switch s[q] {
		case '"', '\'':
			if i != lo && s[i-1] != '=' {
				return lo, i
			}
			i = quoteEnd(s, i, q)
			continue
		case '\n', '\r':
			return lo, i
		case 'n', 'r', 't':
			if q > i {
				return lo, i
			}
		}
		i = q + 1
	}
	return lo, i
}

// continuedLine returns what follows the backslash and line break at i, or i.
func continuedLine(s string, i int) int {
	q := i
	for q < len(s) && s[q] == '\\' {
		q++
	}
	rest := s[q:]
	switch {
	case q == i:
		return i
	case strings.HasPrefix(rest, "\r\n"):
		return q + 2
	case strings.HasPrefix(rest, "\n"), q-i >= 3 && strings.HasPrefix(rest, "n"):
		return q + 1
	}
	return i
}

// quoteEnd returns where the quoted string ends whose backslashes start at i and
// whose quote is at q. The quote that closes it has no more backslashes.
func quoteEnd(s string, i, q int) int {
	slashes := 0
	for k := q + 1; k < min(len(s), q+maxQuoted); k++ {
		switch s[k] {
		case '\\':
			slashes++
			continue
		case s[q]:
			if slashes <= q-i || s[q] == '\'' {
				return k + 1
			}
		}
		slashes = 0
	}
	if k := strings.IndexByte(s[q:], '\n'); k >= 0 {
		return q + k
	}
	return len(s)
}

// unquoted returns the inside of the word s[lo:hi].
func unquoted(s string, lo, hi int) (int, int) {
	q := lo
	for q < hi && s[q] == '\\' {
		q++
	}
	if q == hi || s[q] != '"' && s[q] != '\'' {
		return lo, hi
	}
	if hi-1 > q && s[hi-1] == s[q] {
		hi--
		for k := lo; k < q && hi-1 > q && s[hi-1] == '\\'; k++ {
			hi--
		}
	}
	return q + 1, hi
}
