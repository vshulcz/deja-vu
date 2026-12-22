// Package doctor holds the shapes a doctor run reports with.
//
// The check code still lives in cmd/deja; the report format lives here so the
// CLI stops owning it and the checks can move over without dragging the JSON
// shape along. The types are the same ones the CLI used under their old
// unexported names: cmd/deja aliases them, so every existing reference and the
// output in cmd/deja/testdata/doctor.json stay exactly as they were.
package doctor

import (
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/vault"
)

// Store is one harness store as doctor found it: the paths it looked at, how
// many files and sessions they hold, and the state to print.
type Store struct {
	Name  string   `json:"name"`
	State string   `json:"state"`
	Paths []string `json:"paths"`
	Files int      `json:"files"`
	// IndexedSessions is the other half of the pair the human line has printed
	// since #861: files against sessions is how collapsing shows, and a reader
	// of --json could see only the files (#1088). Imported is counted apart for
	// the same reason the printed line separates it (#894).
	IndexedSessions int `json:"indexed_sessions"`
	Imported        int `json:"indexed_from_elsewhere,omitempty"`
	// Denied names the path that refused to be read, so the warning can point
	// at the directory to fix rather than at the harness (#802). Partial says
	// the rest of the store was readable: sessions are missing from recall
	// rather than the whole harness (#816).
	// Unchecked says the permission walk stopped at its budget, so no
	// permission problem past that point was looked for (#1025).
	// Skipped is why part of the store could not be read at all — a missing
	// sqlite3 or zstd CLI. The text row has carried it in its detail; a reader
	// of --json saw a state and no reason (#1758).
	// Error is what the parser said when it refused the store. Without it the
	// report told a person their format may have changed and asked them to
	// report it, and the report they could send carried no more than the word
	// "unreadable" — neither they nor we could tell a renamed column from a
	// locked database from a missing CLI (#1642).
	// NeverRead is how many of the store's transcripts the index has no state
	// for at all. The printed row carries it for the same reason it carries
	// the files-against-sessions pair, and a reader of --json could see
	// neither: a store's session count of zero reads as "nothing written yet"
	// rather than "five files never opened" (#3747).
	// Note is why a missing store may hold no files on a machine that runs
	// the harness: current Amp keeps its threads on ampcode.com (#4355).
	NeverRead int    `json:"never_read,omitempty"`
	Note      string `json:"note,omitempty"`
	Error     string `json:"error,omitempty"`
	Denied    string `json:"denied,omitempty"`
	Skipped   string `json:"skipped,omitempty"`
	Partial   bool   `json:"partial,omitempty"`
	Unchecked bool   `json:"unchecked,omitempty"`
}

// Component is a single tool doctor checks for, named by its state and the path
// it was found at.
type Component struct {
	State string `json:"state"`
	Path  string `json:"path,omitempty"`
	Error string `json:"error,omitempty"`
}

// AutoStatus is one auto-recall wiring, in the same four states the text
// report prints: wired, stale (the file is there and nothing in it calls deja),
// missing, and plugin (the harness carries its own); aider adds broken, a
// read: entry naming a context file that is gone (#4327). BinaryMissing is the state
// an upgrade leaves — the entry is there, wired, and names a path that no
// longer exists, so every hook exits 127 and nothing else says so.
type AutoStatus struct {
	Name          string `json:"name"`
	State         string `json:"state"`
	Path          string `json:"path,omitempty"`
	BinaryMissing bool   `json:"binary_missing,omitempty"`
	// SwitchedOff marks a wired row the user turned off in the harness, the
	// key the mcp rows use: the file is ours and the harness skips it (#4359).
	SwitchedOff bool `json:"switched_off,omitempty"`
}

// IndexReport is the index component. It carries stale_stores, which
// docs/json-output.md documents and which the sqlite3 component has no meaning
// for — sharing one struct put the field in both. omitempty is deliberately
// absent: the document names the three keys that may be missing and this is
// not one of them, so with omitempty the zero the example shows was the one
// value never written, and a script reading it raised on every machine whose
// index was fresh (#1710).
type IndexReport struct {
	State       string `json:"state"`
	Path        string `json:"path,omitempty"`
	StaleStores int    `json:"stale_stores"`
	// SessionsAhead counts sessions stamped later than this machine's clock.
	// One of those leads `deja last` and the digest's recent block until the
	// data is edited, and it arrives from an ordinary place: a hand-written
	// note's ts (#2063), or a store whose stamps were read in the wrong unit
	// (#2102). doctor has named the same fact for a peer since #1855.
	SessionsAhead int `json:"sessions_stamped_ahead"`
	// SourcesReadAt is when deja last walked this machine's stores, which is
	// not when the index was last written: an import rewrites the manifest
	// without opening a transcript, and a machine that syncs on a timer looked
	// freshly indexed on every surface that compared against the build time
	// (#3747). Empty when the store predates the field, and the word "never"
	// when an import built the index and nothing local has been read at all.
	SourcesReadAt string `json:"sources_read_at,omitempty"`
	// Format is how the store on disk relates to this build, when it is not
	// what this build writes. The text screen has carried a `format` row for
	// this since #877 and the JSON carried nothing, so a script watching index
	// health read "ok" on a store whose recall was off — the same miss #2292
	// closed for damage (#3600). Omitted when the store is current, which is
	// every ordinary run.
	Format string `json:"format,omitempty"`
}

// VersionReport is the build against the latest release.
type VersionReport struct {
	State   string `json:"state"`
	Current string `json:"current"`
	Latest  string `json:"latest,omitempty"`
}

// Report is the whole `deja doctor --json` document.
type Report struct {
	SchemaVersion int         `json:"schema_version"`
	Stores        []Store     `json:"stores"`
	Index         IndexReport `json:"index"`
	MCP           []MCPStatus `json:"mcp"`
	// AutoRecall is the other half of an install and the half that fails
	// silently: an MCP server is a tool the agent may call, these files are
	// what make memory arrive without anyone asking. The text report has named
	// their state since the rows existed, and a script reading this JSON could
	// see a missing sqlite3 but not a hook that runs a binary which is gone —
	// the state an upgrade leaves behind, where every hook exits 127.
	AutoRecall []AutoStatus `json:"auto_recall"`
	// Commands is the third thing an install writes. A `/deja` under a name
	// nobody types is the same kind of silent failure as a hook that is not
	// approved, and it happened for a release (#3655).
	Commands []CommandStatus `json:"commands"`
	SQLite3  Component       `json:"sqlite3"`
	// Git is the other tool the text report names, and what it is needed for
	// degrades in silence: changed-file notes, worktree names, the task signal.
	// A machine checking this install could see a missing sqlite3 and not a
	// missing git (#2411).
	Git     Component                      `json:"git"`
	Version VersionReport                  `json:"version"`
	Config  *ConfigReport                  `json:"config,omitempty"`
	Embed   *EmbedReport                   `json:"embed,omitempty"`
	Policy  PolicyReport                   `json:"policy"`
	Vault   vault.DiagnosticStatus         `json:"vault"`
	Ingest  map[string]index.HarnessIngest `json:"ingest_health,omitempty"`
	// IngestFiles is where those counts came from. Without it the pointer at
	// the end of doctor's ingest line led back to the numbers it had just
	// printed, and the file to fix was never named (#2189).
	IngestFiles map[string]index.FileIngest `json:"ingest_files,omitempty"`
	Sync        SyncReport                  `json:"sync"`
	Teams       []TeamStatus                `json:"teams,omitempty"`
	IndexRuns   []index.Run                 `json:"index_runs,omitempty"`
	Deep        *index.DeepReport           `json:"deep,omitempty"`
}

// TeamStatus is one team this machine belongs to, as doctor reports it.
type TeamStatus struct {
	ID           string `json:"id"`
	Name         string `json:"name,omitempty"`
	MemberID     string `json:"member_id"`
	Mode         string `json:"mode"`
	Remote       string `json:"remote,omitempty"`
	CardsActive  int    `json:"cards_active"`
	QueuePending int    `json:"queue_pending"`
	PendingPush  bool   `json:"pending_push,omitempty"`
	LastSyncTS   string `json:"last_sync_ts,omitempty"`
	LastError    string `json:"last_error,omitempty"`
}

// SyncReport is the Sync section in the machine form. The text report has
// had it since sync landed — "a sync that stops does not announce itself" is
// the whole reason it exists — while `--json` had no key at all, so the one
// reader that could watch it unattended could not see a peer that had been
// failing for a week (#1838). The same gap the policy block had in #1027.
//
// Peers is never omitted: a machine with no peers has an empty list, which a
// script can tell apart from a deja too old to report at all.
type SyncReport struct {
	// State is ok or unreadable. A file deja cannot parse used to read exactly
	// like a machine with no peers, on both surfaces, while sync walked nothing
	// (#1840) — the same distinction policy.state has drawn since #1027.
	State string       `json:"state"`
	Error string       `json:"error,omitempty"`
	Peers []PeerReport `json:"peers"`
	// Imported is what arrived from machines with no peer row — the state a
	// first exchange leaves, before `deja sync ssh` names a target. The text
	// report says it since #2379, and a tool reading this saw a machine that
	// had never exchanged anything (#2382). Omitted when there is none, so a
	// reader can tell "nothing arrived" from a deja too old to report it.
	Imported []ImportedReport `json:"imported,omitempty"`
}

// ImportedReport is one machine that sent work this one keeps, named as
// the records name it.
type ImportedReport struct {
	Machine  string `json:"machine"`
	Sessions int    `json:"sessions"`
}

// PeerReport is one machine, carrying what the text line carries.
type PeerReport struct {
	Host string `json:"host"`
	// Machine is the name that host turns out to be — what the sending machine
	// calls itself, learned from the records a pull brings. It is the name
	// `sessions_from_there` is counted by and the one every listing prints for
	// imported work, so without it a consumer cannot join a peer row to the
	// sessions that came from it (#2423). Absent until the machine has said.
	Machine string `json:"machine,omitempty"`
	// The two directions fail apart, and a host that takes what this machine
	// sends while sending nothing back is a broken sync that reads as a
	// working one — so they are separate keys rather than one "last exchange".
	LastPush string `json:"last_push,omitempty"`
	LastPull string `json:"last_pull,omitempty"`
	// Sessions is how much of this index came from there, the number the text
	// line prints as "N sessions from there".
	Sessions int `json:"sessions_from_there"`
	// LastError is why the most recent exchange failed. Bounded, unlike Host:
	// nothing acts on this string, and a remote can make it arbitrarily long.
	LastError string `json:"last_error,omitempty"`
	// Ahead marks a stamp later than this machine's clock. The age of such a
	// stamp is negative, and everything under a minute reads as "just now", so
	// a peer seventy years out looked like the healthiest machine on the
	// screen that exists to show a stopped sync (#1855). Not the session rule:
	// a peer gets peerClockSlack first, for the reason peerStampedAhead gives
	// (#1865).
	Ahead bool `json:"stamped_ahead,omitempty"`
}

// ConfigReport is the user config doctor found and the keys it sets.
type ConfigReport struct {
	Path     string   `json:"path"`
	Exists   bool     `json:"exists"`
	Valid    bool     `json:"valid"`
	Error    string   `json:"error,omitempty"`
	Unknown  []string `json:"unknown,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Keys     []string `json:"keys,omitempty"`
}

// PolicyReport is the trust policy in the machine form. The text report
// has had a block for it since #661 while `--json` had no key at all, so a
// script could not see that recall is switched off on a machine (#1027).
type PolicyReport struct {
	// State is one of default, active, unreadable — what is in force, not what
	// the file says, which is the distinction the text block draws too.
	State       string                `json:"state"`
	Path        string                `json:"path"`
	Error       string                `json:"error,omitempty"`
	Total       int                   `json:"indexed_sessions"`
	Activations map[string]PolicyRule `json:"activations"`
	Ignored     []string              `json:"ignored,omitempty"`
	Inert       []string              `json:"inert,omitempty"`
}

// PolicyRule is one rule of the trust policy doctor read.
type PolicyRule struct {
	Rule     string `json:"rule"`
	Withheld int    `json:"withheld"`
}

// EmbedReport is the Embedding section. State is the endpoint's —
// unavailable or reachable — and Sidecar is the file's, which is a separate
// thing that can fail on its own: a sidecar deja cannot parse used to read
// exactly like never having embedded anything (#1960). Error says why, as it
// does for sync and policy. Two fields rather than one state because the reader
// needs both to know whether re-running `deja embed` can fix it.
type EmbedReport struct {
	State    string  `json:"state"`
	Sidecar  string  `json:"sidecar,omitempty"`
	Error    string  `json:"error,omitempty"`
	Model    string  `json:"model,omitempty"`
	Dim      int     `json:"dim,omitempty"`
	Coverage float64 `json:"coverage"`
}

// MCPStatus is one MCP server entry doctor found wired into a harness.
type MCPStatus struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Path  string `json:"path"`
	// BinaryMissing is the auto_recall field of the same name: the entry is
	// wired and names a deja binary that is no longer there (#4177).
	BinaryMissing bool `json:"binary_missing,omitempty"`
	// SwitchedOff marks a wired entry the user turned off, which the client
	// will not start (#4303).
	SwitchedOff bool `json:"switched_off,omitempty"`
	// PluginMissing marks a dsh layer that names a deja plugin file that is
	// gone, which keeps dsh from starting at all (#4292).
	PluginMissing bool `json:"plugin_missing,omitempty"`
	// Note is the caveat the text row prints under a "wired" it cannot fully
	// vouch for: Cherry Studio's, when only the import file could be read (#4344).
	Note string `json:"note,omitempty"`
}

// CommandStatus is one slash command doctor found installed.
type CommandStatus struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Path  string `json:"path"`
}

type StoreCheck struct {
	name  string
	paths []string
	files []string
	parse func(string) ([]model.Session, error)
}
