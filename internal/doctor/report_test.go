package doctor

import (
	"encoding/json"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
)

// The report is what every script and the docs/json-output.md example read, so
// these tests pin the wire shape rather than the Go shape.

func TestReportSerializesTheDocumentedKeys(t *testing.T) {
	report := Report{
		SchemaVersion: 3,
		Stores:        []Store{{Name: "claude", State: "ok", Paths: []string{"/home/me/.claude"}, Files: 2}},
		Index:         IndexReport{State: "ok", Path: "/home/me/.deja/index", StaleStores: 1},
		MCP:           []MCPStatus{},
		AutoRecall:    []AutoStatus{},
		Commands:      []CommandStatus{},
		SQLite3:       Component{State: "missing"},
		Git:           Component{State: "ok", Path: "/usr/bin/git"},
		Version:       VersionReport{State: "ok", Current: "0.27.0"},
		Policy:        PolicyReport{State: "ok"},
	}

	blob, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var got map[string]json.RawMessage
	if err := json.Unmarshal(blob, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{
		"schema_version", "stores", "index", "mcp", "auto_recall", "commands",
		"sqlite3", "git", "version", "policy",
	} {
		if _, ok := got[key]; !ok {
			t.Errorf("report is missing the %q key scripts read", key)
		}
	}

	var stores []map[string]json.RawMessage
	if err := json.Unmarshal(got["stores"], &stores); err != nil {
		t.Fatalf("stores: %v", err)
	}
	if len(stores) != 1 {
		t.Fatalf("want one store, got %d", len(stores))
	}
	for _, key := range []string{"name", "state", "paths", "files", "indexed_sessions"} {
		if _, ok := stores[0][key]; !ok {
			t.Errorf("store row is missing %q", key)
		}
	}
}

func TestIndexReportAlwaysCarriesStaleStores(t *testing.T) {
	// omitempty here would make a fresh index the one case the key never
	// appears, which is the bug #1710 closed: a reader raised on every machine
	// whose index was current.
	blob, err := json.Marshal(IndexReport{State: "ok"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(blob, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := got["stale_stores"]; !ok {
		t.Fatal("a fresh index must still write stale_stores")
	}
	if _, ok := got["sessions_stamped_ahead"]; !ok {
		t.Fatal("a fresh index must still write sessions_stamped_ahead")
	}
}

func TestOptionalSectionsStayOutOfTheDocumentWhenEmpty(t *testing.T) {
	blob, err := json.Marshal(Report{SchemaVersion: 3})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(blob, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"config", "embed", "deep", "teams", "ingest_health", "ingest_files"} {
		if _, ok := got[key]; ok {
			t.Errorf("%q must not appear when the run did not collect it", key)
		}
	}
}

func TestReportCarriesTheIngestAndVaultShapesThrough(t *testing.T) {
	// The report owns the two shapes it borrows rather than copying their
	// fields, so a change in either package has to keep marshalling here.
	report := Report{
		SchemaVersion: 3,
		Ingest:        map[string]index.HarnessIngest{"claude": {}},
		IngestFiles:   map[string]index.FileIngest{"claude": {}},
	}
	blob, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(blob, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := got["ingest_health"]; !ok {
		t.Error("ingest_health must survive the move")
	}
	if _, ok := got["ingest_files"]; !ok {
		t.Error("ingest_files must survive the move")
	}
}
