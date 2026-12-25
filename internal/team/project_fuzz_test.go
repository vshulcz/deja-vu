package team

import "testing"

func FuzzNormalizeRemoteURL(f *testing.F) {
	f.Add("git@[2001:db8::1]:owner/repo.git")
	f.Add("[2001:db8::1]:owner/repo@work.git")
	f.Add("[::1")
	f.Fuzz(func(_ *testing.T, raw string) {
		NormalizeRemoteURL(raw, nil)
		normalizeAliasValue(raw)
	})
}

func FuzzParseSSHConfig(f *testing.F) {
	f.Add("Host work\nUser 'git#work' # comment")
	f.Add("Host a\nHostName \"unfinished")
	f.Fuzz(func(_ *testing.T, config string) {
		ParseSSHConfig(config)
	})
}
