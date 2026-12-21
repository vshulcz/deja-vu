package team

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

// ImportReport summarizes legacy .deja/*.jsonl migration into team shards.
type ImportReport struct {
	TeamID     string   `json:"team_id"`
	ProjectKey string   `json:"project_key"`
	FilesRead  int      `json:"files_read"`
	Imported   int      `json:"imported"`
	Skipped    int      `json:"skipped"`
	Warnings   []string `json:"warnings,omitempty"`
}

type legacyRecord struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	TopicKey string   `json:"topic_key"`
	Topic    string   `json:"topic"`
	Summary  string   `json:"summary"`
	Title    string   `json:"title"`
	Rule     string   `json:"rule"`
	Text     string   `json:"text"`
	Body     string   `json:"body"`
	Detail   string   `json:"detail"`
	TS       string   `json:"ts"`
	Status   string   `json:"status"`
	Commands []string `json:"commands"`
	Files    []string `json:"files"`
}

// ImportLegacyRepo reads <repoDir>/.deja/{memory,notes,live_rules}.jsonl and writes scrubbed cards
// into entry's shard without deleting or modifying any source file inside .deja/.
func ImportLegacyRepo(ctx context.Context, entry *Entry, repoDir string, opts WriteOptions) (ImportReport, error) {
	if entry == nil || strings.TrimSpace(entry.ID) == "" {
		return ImportReport{}, errors.New("team entry is required")
	}
	if err := ensureVaultUnlocked(); err != nil {
		return ImportReport{}, err
	}

	absRepo, err := filepath.Abs(strings.TrimSpace(repoDir))
	if err != nil {
		return ImportReport{}, err
	}
	manifest, _ := LoadManifest(entry.LocalDir)
	projectKey, repoRoot, pErr := ResolveProjectKey(ctx, absRepo, manifest)
	if pErr != nil || projectKey == "" {
		repoRoot = absRepo
		projectKey = localProjectKey(cleanRemotePath(filepath.ToSlash(absRepo)))
	}

	rep := ImportReport{TeamID: entry.ID, ProjectKey: projectKey}
	seenSummary := make(map[string]bool)

	opts.Direct = true
	if opts.Scrub.RepoRoot == "" {
		opts.Scrub.RepoRoot = repoRoot
	}

	sources := []struct {
		file        string
		defaultKind string
	}{
		{"memory.jsonl", KindGotcha},
		{"notes.jsonl", KindGotcha},
		{"live_rules.jsonl", KindDecision},
	}

	for _, src := range sources {
		path := filepath.Join(absRepo, ".deja", src.file)
		data, err := os.ReadFile(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return rep, err
		}
		rep.FilesRead++

		scanner := bufio.NewScanner(strings.NewReader(string(data)))
		scanner.Buffer(make([]byte, 0, 64*1024), maxScanTokenSize)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var rec legacyRecord
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				rep.Skipped++
				rep.Warnings = append(rep.Warnings, src.file+": malformed JSON skipped")
				continue
			}
			ev, ok := legacyRecordToEvent(rec, projectKey, src.defaultKind)
			if !ok {
				rep.Skipped++
				continue
			}
			norm := strings.ToLower(strings.TrimSpace(ev.Summary))
			if seenSummary[norm] {
				rep.Skipped++
				continue
			}
			seenSummary[norm] = true

			if _, err := AppendEvent(ctx, entry, ev, opts); err != nil {
				rep.Skipped++
				rep.Warnings = append(rep.Warnings, src.file+": "+err.Error())
				continue
			}
			rep.Imported++
		}
		if err := scanner.Err(); err != nil {
			return rep, err
		}
	}

	return rep, nil
}

func legacyRecordToEvent(rec legacyRecord, projectKey, defaultKind string) (Event, bool) {
	summary := firstNonEmpty(rec.Summary, rec.Rule, rec.Title, rec.Text)
	body := firstNonEmpty(rec.Body, rec.Detail)
	if body == "" && rec.Summary != "" && rec.Text != "" && rec.Text != rec.Summary {
		body = rec.Text
	}
	summary, body = foldLegacySummaryAndBody(summary, body)
	if summary == "" {
		return Event{}, false
	}

	kind := strings.ToLower(strings.TrimSpace(rec.Kind))
	if !ValidKind(kind) {
		kind = defaultKind
	}
	topicKey := strings.TrimSpace(firstNonEmpty(rec.TopicKey, rec.Topic))
	if kind == KindTopic && topicKey == "" {
		kind = KindDecision
	}

	status := strings.ToLower(strings.TrimSpace(rec.Status))
	if status != StatusVerified && status != StatusUnverified {
		status = StatusVerified
	}

	var files []FileRef
	for _, f := range rec.Files {
		f = strings.TrimSpace(f)
		if f != "" {
			files = append(files, FileRef{Path: f})
		}
	}

	return Event{
		ProjectKey: projectKey,
		TS:         strings.TrimSpace(rec.TS),
		Kind:       kind,
		TopicKey:   topicKey,
		Summary:    summary,
		Body:       body,
		Files:      files,
		Commands:   rec.Commands,
		Status:     status,
	}, true
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func foldLegacySummaryAndBody(rawSummary, rawBody string) (summary, body string) {
	rawSummary = strings.ReplaceAll(strings.ReplaceAll(rawSummary, "\r\n", "\n"), "\r", "\n")
	rawBody = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(rawBody, "\r\n", "\n"), "\r", "\n"))
	firstLine := ""
	for line := range strings.SplitSeq(rawSummary, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			firstLine = strings.Join(strings.Fields(t), " ")
			break
		}
	}
	if firstLine == "" {
		return "", ""
	}
	tooLong := utf8.RuneCountInString(firstLine) > MaxSummaryRunes
	multiline := strings.Contains(strings.TrimSpace(rawSummary), "\n")
	summary = firstLine
	if tooLong {
		prefix := utf8cut.Runes(firstLine, MaxSummaryRunes-3)
		if sp := strings.LastIndexByte(prefix, ' '); sp > 0 && utf8.RuneCountInString(prefix[:sp]) >= 180 {
			prefix = prefix[:sp]
		}
		summary = strings.TrimSpace(prefix) + "..."
	}
	body = rawBody
	if multiline || tooLong {
		full := strings.TrimSpace(rawSummary)
		switch {
		case body == "":
			body = full
		case !strings.HasPrefix(body, full):
			body = full + "\n\n" + body
		}
	}
	body = clampUTF8Bytes(body, MaxBodyBytes)
	return summary, body
}

func clampUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return strings.TrimRight(utf8cut.Bytes(s, maxBytes), " \t\n")
}
