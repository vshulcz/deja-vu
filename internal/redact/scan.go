package redact

// ScanKinds evaluates the redaction matchers against s and returns match counts
// by class without mutating files or honoring DEJA_NO_REDACT. When allow is
// non-nil, only the named classes are evaluated.
func ScanKinds(s string, allow map[string]bool) Counts {
	_, counts := redactKinds(s, allow, true)
	return counts
}
