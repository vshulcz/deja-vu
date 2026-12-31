package index

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestExperienceNoiseRejectsUnitCountsGerundsAndTelemetryBanners(t *testing.T) {
	for _, tok := range []string{"402k", "1600B", "400B", "10x", "16px"} {
		for _, quoted := range []bool{false, true} {
			if isPivotCandidateToken(tok, quoted) {
				t.Fatalf("isPivotCandidateToken(%q, %v) = true, want false for unit/count token", tok, quoted)
			}
		}
	}

	for _, tok := range []string{
		"re-deriving",
		"Re-deriving",
		"pre-computing",
		"re-running",
		"auto-merging",
		"double-checking",
		"short-circuiting",
	} {
		if isPivotCandidateToken(tok, false) {
			t.Fatalf("isPivotCandidateToken(%q, false) = true, want false for unquoted hyphenated gerund", tok)
		}
	}

	if !isPivotCandidateToken("tree-shaking", true) {
		t.Fatalf("isPivotCandidateToken(%q, true) = false, want true when quoted", "tree-shaking")
	}
	for _, tok := range []string{
		"tree-sitter",
		"go-chi",
		"sing-box",
		"go-logging",
		"commons-logging",
		"python-keyring",
	} {
		if !isPivotCandidateToken(tok, false) {
			t.Fatalf("isPivotCandidateToken(%q, false) = false, want true for legitimate hyphenated package", tok)
		}
	}

	lines := nonCodeLines(strings.Join([]string{
		"[cmd direct | exit=0 | 45ms | raw 1600B -> 400B | INCOMPLETE: bounded to 1600B]",
		"[cmd direct (mode=direct, no LLM) | exit=0 | 35ms | raw 3473B -> 1437B | INCOMPLETE: bounded to 1600B]",
		"Use offset index instead of scanning.",
	}, "\n"))
	if len(lines) != 1 || lines[0] != "Use offset index instead of scanning." {
		t.Fatalf("nonCodeLines returned %q, want only non-banner prose line", lines)
	}

	bannerOnlyIdx, bannerOnlyProse := findNearestPivotProse([]model.Message{
		{
			Role: "assistant",
			Text: "[tool run | exit=0 | 45ms | raw 1600B -> 400B | INCOMPLETE: instead of full scan]",
		},
		{Role: roleEdit, Text: "/workspace/idx-worker/store.go\nfunc scan() {}"},
	}, 1, 1, 0, true)
	if bannerOnlyIdx != -1 || bannerOnlyProse != "" {
		t.Fatalf("findNearestPivotProse returned (%d, %q) for banner-only message, want (-1, \"\")", bannerOnlyIdx, bannerOnlyProse)
	}

	dir := t.TempDir()
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	noisySession := func(id string, dt time.Duration) model.Session {
		st := t0.Add(dt)
		return model.Session{
			Harness: "claude",
			ID:      id,
			Project: "idx-worker",
			Started: st,
			Updated: st.Add(10 * time.Minute),
			Messages: []model.Message{
				{Role: "user", Text: "investigate slow startup index scan", Time: st},
				{
					Role: "assistant",
					Text: "[cmd direct | exit=0 | 45ms | raw 1600B -> 400B | INCOMPLETE: bounded to 1600B]\n" +
						"Use offset reads instead of 402k scans, rather than re-deriving buckets from 1600B into 400B.",
					Time: st.Add(2 * time.Minute),
				},
				{Role: roleCommand, Text: "go test ./internal/index", Time: st.Add(3 * time.Minute)},
				{Role: roleToolOutput, Text: "ok github.com/vshulcz/deja-vu/internal/index 0.5s", Time: st.Add(3 * time.Minute)},
			},
		}
	}
	pivotSession := model.Session{
		Harness: "claude",
		ID:      "idx-real-pivot-01",
		Project: "idx-worker",
		Started: t0.Add(2 * time.Hour),
		Updated: t0.Add(2*time.Hour + 15*time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "fix cache lock contention", Time: t0.Add(2 * time.Hour)},
			{
				Role: roleEdit,
				Text: "/workspace/idx-worker/cache.go\nvar mu = NewRwLock()",
				Time: t0.Add(2*time.Hour + 2*time.Minute),
			},
			{Role: roleCommand, Text: "go test ./internal/index", Time: t0.Add(2*time.Hour + 3*time.Minute)},
			{Role: roleToolOutput, Text: "deadlock detected across RwLock upgrade", Time: t0.Add(2*time.Hour + 3*time.Minute)},
			{
				Role: "assistant",
				Text: "Replaced RwLock with Mutex because RwLock upgrade deadlocked under contention.",
				Time: t0.Add(2*time.Hour + 4*time.Minute),
			},
			{
				Role: roleEdit,
				Text: "/workspace/idx-worker/cache.go\nvar mu = NewMutex()",
				Time: t0.Add(2*time.Hour + 5*time.Minute),
			},
			{Role: roleCommand, Text: "go test ./internal/index", Time: t0.Add(2*time.Hour + 6*time.Minute)},
			{Role: roleToolOutput, Text: "PASS", Time: t0.Add(2*time.Hour + 6*time.Minute)},
		},
	}
	writeTestStore(t, dir, noisySession("idx-noise-01", 0), noisySession("idx-noise-02", time.Hour), pivotSession)

	items, err := ProjectExperience(dir, []string{"idx-worker"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	var sawRwLock bool
	for _, it := range items {
		sub := strings.ToLower(it.Subject)
		switch sub {
		case "402k", "1600b", "400b", "re-deriving":
			t.Fatalf("unexpected noise experience item extracted: %+v", it)
		case "rwlock":
			if it.Kind == ExperienceAbandoned {
				sawRwLock = true
			}
		}
	}
	if !sawRwLock {
		t.Fatalf("expected real abandoned rwlock pivot in ProjectExperience, got %+v", items)
	}
}

func TestExperienceNoiseRejectsPronounsAndDemonstratives(t *testing.T) {
	t.Run("filters", func(t *testing.T) {
		rejected := []string{
			"You", "you", "YOU", "Your", "your", "yours", "yourself", "yourselves",
			"They", "they", "them", "Their", "their", "theirs", "themselves",
			"She", "she", "Her", "her", "hers", "herself",
			"Him", "him", "His", "his", "himself",
			"Its", "its", "itself",
			"Our", "our", "ours", "ourselves",
			"myself", "mine", "whom", "whose",
			"These", "these", "Those", "those",
			"ты", "вы", "они", "это", "эти",
		}
		for _, tok := range rejected {
			for _, quoted := range []bool{false, true} {
				if isPivotCandidateToken(tok, quoted) {
					t.Fatalf("isPivotCandidateToken(%q, %v) = true, want false", tok, quoted)
				}
			}
			if isEditReversalIdentifier(tok) {
				t.Fatalf("isEditReversalIdentifier(%q) = true, want false", tok)
			}
			if isTechnicalOutputToken(tok) {
				t.Fatalf("isTechnicalOutputToken(%q) = true, want false", tok)
			}
		}

		for _, tok := range []string{"AWS", "SQL", "JWT", "Redis", "RwLock"} {
			if !isPivotCandidateToken(tok, false) {
				t.Fatalf("isPivotCandidateToken(%q, false) = false, want true", tok)
			}
			if !isEditReversalIdentifier(tok) {
				t.Fatalf("isEditReversalIdentifier(%q) = false, want true", tok)
			}
		}
	})

	t.Run("edit_reversal_e2e", func(t *testing.T) {
		dir := t.TempDir()
		t0 := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
		sess := model.Session{
			Harness: "claude",
			ID:      "exp-pronoun-reversal-01",
			Project: "idx-worker",
			Started: t0,
			Updated: t0.Add(10 * time.Minute),
			Touched: []string{"docs/notes.md", "src/cache.rs"},
			Messages: []model.Message{
				{Role: roleEdit, Text: "/workspace/idx-worker/docs/notes.md\nYou should keep your draft concise."},
				{Role: "assistant", Text: "Two reasons — and you caught both: dropped the verbose phrasing from your notes."},
				{Role: roleEdit, Text: "/workspace/idx-worker/docs/notes.md\nKeep the draft concise."},
				{Role: roleEdit, Text: "/workspace/idx-worker/src/cache.rs\nlet lock = RwLock::new(v);"},
				{Role: "tool", Text: "error: deadlock in RwLock during write"},
				{Role: "assistant", Text: "Dropped RwLock and switched to Mutex to stop the write deadlock."},
				{Role: roleEdit, Text: "/workspace/idx-worker/src/cache.rs\nlet lock = Mutex::new(v);"},
			},
		}
		writeTestStore(t, dir, sess)

		items, err := ProjectExperience(dir, []string{"idx-worker"})
		if err != nil {
			t.Fatalf("ProjectExperience: %v", err)
		}
		var sawRwLock bool
		for _, it := range items {
			sub := strings.ToLower(it.Subject)
			switch sub {
			case "you", "your":
				t.Fatalf("unexpected pronoun experience item extracted: %+v", it)
			case "rwlock":
				if it.Kind == ExperienceAbandoned {
					sawRwLock = true
				}
			}
		}
		if !sawRwLock {
			t.Fatalf("expected real abandoned rwlock pivot in ProjectExperience, got %+v", items)
		}
	})
}

func TestExperiencePivotVerbClassesAndGenericStopwords(t *testing.T) {
	for _, tok := range []string{
		"now", "safety", "simplicity", "clarity", "avoid", "prevent", "keep", "make", "testing",
	} {
		if isPivotCandidateToken(tok, false) {
			t.Fatalf("isPivotCandidateToken(%q, false) = true, want false for generic stopword", tok)
		}
	}

	dir := t.TempDir()
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	sess := model.Session{
		Harness: "claude",
		ID:      "exp-verb-classes-01",
		Project: "idx-worker",
		Started: t0,
		Updated: t0.Add(20 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Instead of `fooBar`, keep it plain.", Time: t0},
			{Role: "assistant", Text: "Switched away from `oldQueue` to `newQueue` because retries stalled.", Time: t0.Add(time.Minute)},
			{Role: "assistant", Text: "Replaced `legacyCodec` by `fastCodec` because decode panicked.", Time: t0.Add(2 * time.Minute)},
			{Role: "assistant", Text: "Dropped `betaFlag` for simplicity.", Time: t0.Add(3 * time.Minute)},
			{Role: "assistant", Text: "Removed `oldCache` to avoid races.", Time: t0.Add(4 * time.Minute)},
			{Role: "assistant", Text: "Removed `sidecarV1` along with `helperV1`.", Time: t0.Add(5 * time.Minute)},
			{Role: "assistant", Text: "Deprecated `soapClient` together with `xmlAdapter`.", Time: t0.Add(6 * time.Minute)},
			{Role: "assistant", Text: "Stopped using `slowHash` in favor of `fastHash`.", Time: t0.Add(7 * time.Minute)},
			{Role: "assistant", Text: "Scrapped `draftEngine` and switched to `finalEngine`.", Time: t0.Add(8 * time.Minute)},
			{Role: "assistant", Text: "Dropped `bullmq` for `pg-boss` because eviction dropped jobs.", Time: t0.Add(9 * time.Minute)},
			{Role: "assistant", Text: "Dropped `alphaFlag` for performance.", Time: t0.Add(10 * time.Minute)},
			{Role: "assistant", Text: "Removed `legacyHook` for `billingFlow`.", Time: t0.Add(11 * time.Minute)},
		},
	}
	writeTestStore(t, dir, sess)

	items, err := ProjectExperience(dir, []string{"idx-worker"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	bySub := map[string]ExperienceItem{}
	for _, it := range items {
		if it.Kind == ExperienceAbandoned {
			bySub[it.Subject] = it
		}
	}
	if _, bad := bySub["foobar"]; bad {
		t.Fatalf("bare 'instead of' must not mine abandoned item: %+v", bad)
	}
	wantRepl := map[string]string{
		"oldqueue":    "newQueue",
		"legacycodec": "fastCodec",
		"betaflag":    "",
		"oldcache":    "",
		"sidecarv1":   "",
		"soapclient":  "",
		"slowhash":    "fastHash",
		"draftengine": "finalEngine",
		"bullmq":      "pg-boss",
		"alphaflag":   "",
		"legacyhook":  "",
	}
	for sub, repl := range wantRepl {
		it, ok := bySub[sub]
		if !ok {
			t.Errorf("missing abandoned item %q in %+v", sub, items)
			continue
		}
		if it.Replacement != repl {
			t.Errorf("%q Replacement = %q, want %q", sub, it.Replacement, repl)
		}
	}
}

func TestExperienceSidecarV23AndTokenPlausibility(t *testing.T) {
	if experienceSidecarVersion != 23 {
		t.Fatalf("experienceSidecarVersion = %d, want 23", experienceSidecarVersion)
	}

	homeBase := filepath.Base(mustUserHomeDir(t))
	stopwords := []string{
		"along", "aside", "beside", "besides", "together", "apart",
		"across", "around", "behind", "beyond", "within", "without",
		"hook", "hooks",
	}
	for _, tok := range stopwords {
		for _, quoted := range []bool{false, true} {
			if isPivotCandidateToken(tok, quoted) {
				t.Errorf("isPivotCandidateToken(%q, %v) = true, want false", tok, quoted)
			}
		}
		if IsPlausibleExperienceToken("repo:github.com/acme/widget", tok) {
			t.Errorf("IsPlausibleExperienceToken(%q) = true, want false", tok)
		}
	}

	modTokens := map[string]bool{}
	collectModulePathTechTokens("github.com/acme/widget/v2", modTokens)
	if modTokens["acme"] {
		t.Errorf("collectModulePathTechTokens leaked forge owner acme: %+v", modTokens)
	}
	if !modTokens["widget"] || !modTokens["github.com/acme/widget/v2"] {
		t.Errorf("collectModulePathTechTokens missing widget or full module path: %+v", modTokens)
	}
	twoSegTokens := map[string]bool{}
	collectModulePathTechTokens("gopkg.in/yaml.v3", twoSegTokens)
	if !twoSegTokens["yaml.v3"] || !twoSegTokens["yaml"] {
		t.Errorf("collectModulePathTechTokens dropped 2-segment package tokens: %+v", twoSegTokens)
	}

	selfCases := []struct {
		project string
		sub     string
		want    bool
	}{
		{"github.com/acme/widget", "acme", true},
		{"repo:github.com/acme/widget", "acme", true},
		{"imported:github.com/acme/widget", "acme", true},
		{"github.com/acme/widget", "widget", true},
		{"github.com/acme/widget", "badger", false},
		{"repo:github.com/acme/widget", "Users/alex", true},
		{"repo:github.com/acme/widget", homeBase, true},
		{"", "Users/alex", true},
	}
	for _, tc := range selfCases {
		if got := isProjectSelfSubject(tc.project, tc.sub); got != tc.want {
			t.Errorf("isProjectSelfSubject(%q, %q) = %v, want %v", tc.project, tc.sub, got, tc.want)
		}
	}

	plausibleCases := []struct {
		tok  string
		want bool
	}{
		{"along", false},
		{"avoid", false},
		{"hook", false},
		{"still-open", false},
		{"user", false},
		{"stash", false},
		{"acme", false},
		{homeBase, false},
		{"readManifestCached", true},
		{"sqlite", true},
		{"tree-shaking", true},
		{"git commit --amend", true},
	}
	for _, tc := range plausibleCases {
		if got := IsPlausibleExperienceToken("repo:github.com/acme/widget", tc.tok); got != tc.want {
			t.Errorf("IsPlausibleExperienceToken(%q) = %v, want %v", tc.tok, got, tc.want)
		}
	}
}

func mustUserHomeDir(t *testing.T) string {
	t.Helper()
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		t.Skip("os.UserHomeDir unavailable")
	}
	return h
}
