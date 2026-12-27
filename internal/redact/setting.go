package redact

import (
	"regexp"
	"strings"
)

// secretSetting matches the name of a setting that holds a secret, as in
// `npm config set //host/:_authToken …`, `aws configure set aws_secret_access_key …`
// and `poetry config pypi-token.pypi …`.
var secretSetting = regexp.MustCompile(`(?i)(?:[_.:/-](?:pass|auth)|password|passwd|passphrase|pwd|secret|token|api[_-]?key|(?:access|secret|account)[_-]?key)$` +
	`|^(?:pypi-token|git(?:hub|lab)-(?:oauth|token)|bearer)\.`)

// basicSetting is followed by a user name and then by the password, in poetry
// and composer.
const basicSetting = "http-basic."

// secretFlag says that the setting holds a secret, whatever its name, in pulumi:
// `pulumi config set --secret NAME VALUE`.
const secretFlag = "--secret"

// settingValues returns where the values of the secret settings are in the
// command whose arguments follow the space at i, and where the command ends. The
// value is the word after the name, or follows a `=`.
func settingValues(s string, i int) (values [][2]int, end int) {
	name, skip := "", false
	for {
		lo, hi := shellWord(s, i)
		if lo == hi {
			return values, i
		}
		i = hi
		if s[lo] == '-' {
			if s[lo:hi] == secretFlag {
				name, skip = "password", true
			}
			continue
		}
		if skip {
			skip = false
			continue
		}
		lo, hi = unquoted(s, lo, hi)
		word := s[lo:hi]
		if name == "" {
			key, _, assigned := strings.Cut(word, "=")
			switch {
			case strings.HasPrefix(key, basicSetting):
				name, skip = "password", true
				continue
			case !secretSetting.MatchString(key):
				continue
			case strings.ToLower(key) == key && !strings.ContainsAny(key, "_.:/-"):
				// `password` can be a word of a sentence, so the value has to look like one.
				key = "token"
			}
			name = key
			if !assigned {
				continue
			}
			lo += len(word) - len(word[strings.IndexByte(word, '=')+1:])
			word = s[lo:hi]
		}
		if !isStoreReference(word) && !notANamedSecret(name, word) && !proseWordAfterFlag(" ", word) && !isRedirection(s, lo, word) {
			values = append(values, [2]int{lo, hi})
		}
		name = ""
	}
}

// loginTokens returns where the tokens are in a login command that takes one as an
// argument. The other arguments are flags and their values, so a token has to
// look like one.
func loginTokens(s string, i int) (values [][2]int, end int) {
	for {
		lo, hi := shellWord(s, i)
		if lo == hi {
			return values, i
		}
		i = hi
		lo, hi = unquoted(s, lo, hi)
		word := s[lo:hi]
		if len(word) >= 16 && word[0] != '-' && !strings.ContainsAny(strings.TrimRight(word, "="), "=:/<>") &&
			!isStoreReference(word) && !notANamedSecret("token", word) {
			values = append(values, [2]int{lo, hi})
		}
	}
}

// isRedirection reports whether the word at lo sends output to a file, as
// `2>/dev/null` does.
func isRedirection(s string, lo int, word string) bool {
	return strings.ContainsAny(word, "<>") && s[lo-1] == ' '
}
