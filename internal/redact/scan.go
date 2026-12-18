package redact

// ScanKinds evaluates the redaction matchers against s and returns match counts
// by class without mutating files or honoring DEJA_NO_REDACT. When allow is
// non-nil, only the named classes are evaluated.
func ScanKinds(s string, allow map[string]bool) Counts {
	_, counts := redactKinds(s, allow, true)
	return counts
}

// TextAlways strips terminal escapes and applies every redaction rule without
// honoring DEJA_NO_REDACT. Used on team-shared writes that leave the machine.
func TextAlways(s string) (string, Counts) {
	if s == "" {
		return "", Counts{}
	}
	out, counts := scanPass(StripEscapes(s), nil, true)
	if counts == nil {
		return out, Counts{}
	}
	return out, counts
}
