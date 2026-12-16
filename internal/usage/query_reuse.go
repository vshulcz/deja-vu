package usage

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/nfcfold"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/vault"
)

const (
	maxQueryTags    = 8
	queryTagContext = "deja-usage-qtag:"
)

var genericFileStems = map[string]bool{
	"main": true, "index": true, "init": true,
	"test": true, "tests": true, "util": true, "utils": true,
	"helper": true, "helpers": true, "common": true,
	"config": true, "types": true, "model": true,
}

var framingQueryWords = map[string]bool{
	"fix": true, "fixed": true, "fixes": true,
	"bug": true, "bugs": true,
	"issue": true, "issues": true,
	"error": true, "errors": true,
	"fail": true, "failed": true, "failing": true, "failure": true,
	"test": true, "tests": true, "testing": true,
	"file": true, "files": true,
	"code": true, "check": true, "run": true, "build": true,
	"add": true, "update": true, "change": true,
	"refactor": true, "debug": true,
}

// RecordServedQueryFromInto writes a served usage event with hashed query
// subject tags and its matching snapshot record at one timestamp.
func RecordServedQueryFromInto(indexDir, kind, q, digest, into string, sessions int, raw int64, ids, projects []string, policyName string) {
	at := time.Now().UTC()
	var qtags []string
	if sessions > 0 && len(ids) > 0 && (kind == KindRecall || kind == KindContext || kind == KindBlame) {
		qtags = queryTags(indexDir, q)
	}
	recordEvent(indexDir, Event{
		Time:       at,
		Kind:       kind,
		Bytes:      len(digest),
		Sessions:   sessions,
		Empty:      sessions == 0,
		RawBytes:   raw,
		SessionIDs: ids,
		QueryTags:  qtags,
		Into:       into,
		Hash:       digestHash(indexDir, digest),
	})
	snapshotWriteIntoAt(indexDir, kind, digest, into, sessions, policyName, nil, projects, at)
}

// WornSessionsForQuery counts per-session recalls in the retention window
// whose subject tags overlap q, keeping unrelated topics from inheriting
// wornBoost. ID-resolved recall_context calls inherit the preceding recall's
// subject tags for that session.
func WornSessionsForQuery(indexDir, q string) map[string]int {
	return WornSessionsForQuerySince(indexDir, q, time.Time{})
}

// WornSessionsForQuerySince is WornSessionsForQuery for events after since.
var (
	kindRecallBytes = []byte(KindRecall)
	kindBlameBytes  = []byte(KindBlame)
	jsonEscapeBytes = []byte(`\u`)
)

func eachWornCandidateEvent(p string, fn func(Event)) {
	f, err := os.Open(p)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 4096), 1<<20)
	for s.Scan() {
		b := s.Bytes()
		if !bytes.Contains(b, jsonEscapeBytes) &&
			!bytes.Contains(b, kindRecallBytes) &&
			!bytes.Contains(b, kindBlameBytes) {
			continue
		}
		var e Event
		if json.Unmarshal(b, &e) == nil && e.usable() &&
			(e.Kind == KindRecall || e.Kind == KindContext || e.Kind == KindBlame) {
			fn(e)
		}
	}
}

// WornSessionsForQuerySince returns the count of worn recall, context, and blame
// events matching q's query tags per session ID after since (or all events if since is zero).
func WornSessionsForQuerySince(indexDir, q string, since time.Time) map[string]int {
	want := queryTags(indexDir, q)
	if len(want) == 0 {
		return nil
	}
	wantSet := make(map[string]struct{}, len(want))
	for _, tag := range want {
		wantSet[tag] = struct{}{}
	}

	out := map[string]int{}
	lastTags := map[string][]string{}
	eachWornCandidateEvent(Path(indexDir), func(e Event) {
		if len(e.QueryTags) > 0 {
			for _, id := range e.SessionIDs {
				lastTags[id] = e.QueryTags
			}
		}
		if !since.IsZero() && !e.Time.After(since) {
			return
		}
		if len(e.QueryTags) > 0 {
			if tagsOverlap(e.QueryTags, wantSet) {
				for _, id := range e.SessionIDs {
					out[id]++
				}
			}
			return
		}
		if e.Kind == KindContext {
			for _, id := range e.SessionIDs {
				if tagsOverlap(lastTags[id], wantSet) {
					out[id]++
				}
			}
		}
	})
	if len(out) == 0 {
		return nil
	}
	return out
}

func tagsOverlap(tags []string, want map[string]struct{}) bool {
	for _, tag := range tags {
		if _, ok := want[tag]; ok {
			return true
		}
	}
	return false
}

func queryTags(indexDir, q string) []string {
	terms := reuseTerms(q)
	if len(terms) == 0 {
		return nil
	}
	var dek []byte
	useHMAC := vault.Enabled()
	if useHMAC {
		var err error
		dek, err = vault.CheckUnlocked(indexDir)
		if err != nil || len(dek) == 0 {
			return nil
		}
	}
	tags := make([]string, 0, len(terms))
	seen := make(map[string]struct{}, len(terms))
	for _, term := range terms {
		tag := queryTagHash(term, dek, useHMAC)
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		tags = append(tags, tag)
	}
	return tags
}

func queryTagHash(term string, dek []byte, useHMAC bool) string {
	if useHMAC {
		mac := hmac.New(sha256.New, dek)
		mac.Write([]byte(queryTagContext))
		mac.Write([]byte(term))
		return hex.EncodeToString(mac.Sum(nil)[:8])
	}
	h := sha256.New()
	h.Write([]byte(queryTagContext))
	h.Write([]byte(term))
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func reuseTerms(q string) []string {
	composed := nfcfold.Compose(strings.TrimSpace(q))
	if composed == "" {
		return nil
	}
	cleaned := cleanQueryLineRefs(composed)
	base := query.RelevanceTerms(cleaned)
	if len(base) == 0 {
		for _, tok := range query.Tokens(composed) {
			if query.IsStopWord(tok) || len([]rune(tok)) < 2 {
				continue
			}
			base = append(base, tok)
		}
	}
	if len(base) == 0 {
		return nil
	}

	var expanded []string
	for _, tok := range base {
		expanded = append(expanded, tok)
		if strings.Contains(tok, "/") || hasFileExtension(tok) {
			b := path.Base(tok)
			if len([]rune(b)) >= 3 && !query.IsStopWord(b) {
				expanded = append(expanded, b)
			}
			if ext, ok := splitFileExt(b); ok {
				stem := strings.TrimSuffix(b, "."+ext)
				if len([]rune(stem)) >= 3 && !genericFileStems[stem] && !query.IsStopWord(stem) {
					expanded = append(expanded, stem)
				}
			}
		}
	}

	var specific []string
	for _, tok := range expanded {
		if !framingQueryWords[tok] {
			specific = append(specific, tok)
		}
	}
	if len(specific) > 0 {
		expanded = specific
	}

	seen := make(map[string]struct{}, len(expanded))
	out := make([]string, 0, min(len(expanded), maxQueryTags))
	for _, tok := range expanded {
		if _, ok := seen[tok]; ok {
			continue
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
		if len(out) == maxQueryTags {
			break
		}
	}
	return out
}

func cleanQueryLineRefs(q string) string {
	fields := strings.Fields(q)
	for i, f := range fields {
		fields[i] = stripPathLineRef(f)
	}
	return strings.Join(fields, " ")
}

func stripPathLineRef(field string) string {
	norm := strings.ReplaceAll(field, `\`, "/")
	if idx := strings.LastIndex(norm, "#L"); idx > 0 {
		prefix, suffix := norm[:idx], norm[idx+2:]
		if isLineRange(suffix) && looksPathOrFile(prefix) {
			return prefix
		}
	}
	if idx := strings.LastIndexByte(norm, ':'); idx > 0 {
		prefix, suffix := norm[:idx], norm[idx+1:]
		if isLineRange(suffix) && looksPathOrFile(prefix) {
			return prefix
		}
	}
	return norm
}

func isLineRange(s string) bool {
	if s == "" {
		return false
	}
	parts := strings.Split(s, "-")
	if len(parts) > 2 {
		return false
	}
	for _, p := range parts {
		p = strings.TrimPrefix(p, "L")
		if p == "" {
			return false
		}
		for i := range len(p) {
			if p[i] < '0' || p[i] > '9' {
				return false
			}
		}
	}
	return true
}

func looksPathOrFile(s string) bool {
	return strings.Contains(s, "/") || hasFileExtension(strings.ToLower(s))
}

func hasFileExtension(s string) bool {
	_, ok := splitFileExt(s)
	return ok
}

func splitFileExt(s string) (string, bool) {
	dot := strings.LastIndexByte(s, '.')
	if dot <= 0 || dot == len(s)-1 {
		return "", false
	}
	ext := s[dot+1:]
	if len(ext) > 6 {
		return "", false
	}
	for i := range len(ext) {
		c := ext[i]
		if c < 'a' || c > 'z' {
			return "", false
		}
	}
	return ext, true
}
