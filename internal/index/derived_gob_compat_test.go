package index

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

type testFlatSessionMeta struct {
	ID            string
	Harness       string
	Project       string
	Path          string
	Title         string
	Started       time.Time
	Updated       time.Time
	Ord           uint32
	Asked         []uint64
	Touched       []string
	Settled       string
	RanCommand    bool
	Shared        bool
	AgentTitle    bool
	SharedStarted time.Time
	SharedUpdated time.Time
	Copies        []string
	OrigID        string
	RemoteID      string
	Kind          string
	Parent        string
	Agent         string
	Model         *model.Model
	Tokens        *model.Tokens
	ToolCalls     map[string]int
	ToolErrors    int
	Opening       uint64
	From          string
	Lifecycle     string
	LifecycleNote string
	LifecycleAt   string
	GaveUp        bool
	Words         int
	NoText        bool
	Counted       int
	LastMsg       uint64
	TouchHits     []int
	Hit           []uint64
	Rules         []string
	Revokes       []string
	Planted       []string
}

type testFlatManifestCore struct {
	Version            int
	Format             int
	Files              map[string]FileState
	BuiltAt            time.Time
	SourcesReadAt      time.Time
	Generation         string
	Scope              string
	Redacted           int
	RedactionRules     map[string]int
	ExportWatermarks   map[string]int64
	ExportBoundary     map[string][]uint64
	ImportedRecords    map[string]bool
	RecordStrings      []string
	RecordsSize        int64
	DeadRecords        []int64
	DeadBytes          int64
	BucketFiles        int
	IngestHealth       map[string]HarnessIngest
	IngestFiles        map[string]FileIngest
	ExcludeFingerprint string
	AliasFingerprint   string
	ToolFingerprint    string
	Compactions        map[string]CompactionState
	KeptDated          bool
	ReadZone           string
	Deferred           map[string]FileState
	PartialOf          int
	SearchOnly         bool
	Empty              map[string]testFlatSessionMeta
}

func TestDerivedGobEmbeddedAndFlatJSONAndGobCompat(t *testing.T) {
	now := time.Unix(1750000100, 0).UTC()
	want := SessionMeta{
		ID:      "s1",
		Harness: "claude",
		Project: "demo",
		Path:    "/tmp/s1.jsonl",
		Title:   "sample session",
		Started: now,
		Updated: now,
		Ord:     7,
		SessionWatermark: SessionWatermark{
			Counted: 12,
			Words:   340,
			LastMsg: 0xdeadbeef,
			Opening: 0xfeedface,
		},
		SessionDerived: SessionDerived{
			Asked:      []uint64{11, 22},
			Touched:    []string{"cmd/deja/main.go"},
			TouchHits:  []int{3},
			Settled:    "go test ./... passed",
			RanCommand: true,
			GaveUp:     true,
			Hit:        []uint64{33, 44},
			Rules:      []string{"go test -race ./..."},
			Revokes:    []string{"make quick"},
			Planted:    []string{"step1"},
		},
		NoText:     true,
		Kind:       "subagent",
		Parent:     "root-1",
		Agent:      "worker",
		Model:      &model.Model{Provider: "openai", ID: "gpt-5.4"},
		Tokens:     &model.Tokens{Input: 100, Output: 50},
		ToolCalls:  map[string]int{"Bash": 2},
		ToolErrors: 1,
	}

	// JSON encoding/decoding must stay completely flat.
	rawJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var obj map[string]any
	if unmarshalErr := json.Unmarshal(rawJSON, &obj); unmarshalErr != nil {
		t.Fatalf("json.Unmarshal map: %v", unmarshalErr)
	}
	for _, key := range []string{"Counted", "Words", "LastMsg", "Opening", "Asked", "Touched", "TouchHits", "Settled", "RanCommand", "GaveUp", "Hit", "Rules", "Revokes", "Planted"} {
		if _, ok := obj[key]; !ok {
			t.Fatalf("JSON object missing top-level field %q: %s", key, rawJSON)
		}
	}
	for _, nested := range []string{"SessionWatermark", "SessionDerived"} {
		if _, ok := obj[nested]; ok {
			t.Fatalf("JSON object unexpectedly wrapped %q: %s", nested, rawJSON)
		}
	}

	// Flat v0.25.4 manifest.gob Empty + legacy sessions.gob decode cleanly.
	flatRow := testFlatSessionMeta{
		ID:         want.ID,
		Harness:    want.Harness,
		Project:    want.Project,
		Path:       want.Path,
		Title:      want.Title,
		Started:    want.Started,
		Updated:    want.Updated,
		Ord:        want.Ord,
		Asked:      want.Asked,
		Touched:    want.Touched,
		Settled:    want.Settled,
		RanCommand: want.RanCommand,
		Kind:       want.Kind,
		Parent:     want.Parent,
		Agent:      want.Agent,
		Model:      want.Model,
		Tokens:     want.Tokens,
		ToolCalls:  maps.Clone(want.ToolCalls),
		ToolErrors: want.ToolErrors,
		Opening:    want.Opening,
		GaveUp:     want.GaveUp,
		Words:      want.Words,
		NoText:     want.NoText,
		Counted:    want.Counted,
		LastMsg:    want.LastMsg,
		TouchHits:  want.TouchHits,
		Hit:        want.Hit,
		Rules:      want.Rules,
		Revokes:    want.Revokes,
		Planted:    want.Planted,
	}

	dirLegacy := t.TempDir()
	flatCore := testFlatManifestCore{
		Version: version,
		Format:  onDiskFormat,
		Files:   map[string]FileState{},
		Empty:   map[string]testFlatSessionMeta{"claude:e1": flatRow},
	}
	if writeErr := writeGobAtomic(filepath.Join(dirLegacy, "manifest.gob"), flatCore); writeErr != nil {
		t.Fatalf("writeGobAtomic manifest.gob: %v", writeErr)
	}
	if writeErr := writeGobAtomic(filepath.Join(dirLegacy, "sessions.gob"), map[string]testFlatSessionMeta{"claude:s1": flatRow}); writeErr != nil {
		t.Fatalf("writeGobAtomic sessions.gob: %v", writeErr)
	}

	gotManifest, err := readManifest(dirLegacy)
	if err != nil {
		t.Fatalf("readManifest legacy flat gob: %v", err)
	}
	assertSessionMetaEqual(t, "legacy.Empty", want, gotManifest.Empty["claude:e1"])
	assertSessionMetaEqual(t, "legacy.Sessions", want, gotManifest.Sessions["claude:s1"])

	// Writing Manifest.Empty via writeManifestOnly and writeManifest decodes back as flat gob.
	for _, tc := range []struct {
		name string
		fn   func(string, Manifest) error
	}{
		{name: "writeManifestOnly", fn: writeManifestOnly},
		{name: "writeManifest", fn: writeManifest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dirOut := t.TempDir()
			if tc.name == "writeManifestOnly" {
				if _, seedErr := writeSessionsBinAtomicStat(filepath.Join(dirOut, "sessions.bin"), map[string]SessionMeta{"claude:s1": want}); seedErr != nil {
					t.Fatalf("seed sessions.bin: %v", seedErr)
				}
			}
			m := Manifest{
				Version:  version,
				Format:   onDiskFormat,
				Files:    map[string]FileState{},
				Sessions: map[string]SessionMeta{"claude:s1": want},
				Empty:    map[string]SessionMeta{"claude:e1": want},
			}
			if runErr := tc.fn(dirOut, m); runErr != nil {
				t.Fatalf("%s: %v", tc.name, runErr)
			}
			var decodedCore testFlatManifestCore
			if decodeErr := readGob(filepath.Join(dirOut, "manifest.gob"), &decodedCore); decodeErr != nil {
				t.Fatalf("readGob flat manifest.gob: %v", decodeErr)
			}
			if len(decodedCore.Empty) != 0 {
				t.Fatalf("manifest.gob retained Empty (%d entries), want 0 after sidecar split", len(decodedCore.Empty))
			}
			var decoded struct {
				Empty map[string]testFlatSessionMeta
			}
			if decodeErr := readGob(filepath.Join(dirOut, ingestStateFile), &decoded); decodeErr != nil {
				t.Fatalf("readGob flat %s: %v", ingestStateFile, decodeErr)
			}
			if !reflect.DeepEqual(decoded.Empty["claude:e1"], flatRow) {
				t.Fatalf("decoded flat Empty mismatch:\ngot:  %+v\nwant: %+v", decoded.Empty["claude:e1"], flatRow)
			}
			gotBack, readErr := readManifest(dirOut)
			if readErr != nil {
				t.Fatalf("readManifest round-trip: %v", readErr)
			}
			assertSessionMetaEqual(t, "roundtrip.Empty", want, gotBack.Empty["claude:e1"])
		})
	}

	if got := toGobSessionMetaMap(nil); got != nil {
		t.Fatalf("toGobSessionMetaMap(nil) = %v, want nil", got)
	}
	if got := fromGobSessionMetaMap(nil); got != nil {
		t.Fatalf("fromGobSessionMetaMap(nil) = %v, want nil", got)
	}
	if got := toGobSessionMetaMap(map[string]SessionMeta{}); got == nil || len(got) != 0 {
		t.Fatalf("toGobSessionMetaMap(empty) = %#v, want empty non-nil map", got)
	}
	if got := fromGobSessionMetaMap(map[string]gobSessionMeta{}); got == nil || len(got) != 0 {
		t.Fatalf("fromGobSessionMetaMap(empty) = %#v, want empty non-nil map", got)
	}
}
