package index

import "github.com/vshulcz/deja-vu/internal/model"

import "time"

// gobSessionMeta mirrors SessionMeta's flat v0.25.4 layout for encoding/gob
// decoding and encoding of manifest.gob Empty rows and legacy sessions.gob
// files. encoding/gob encodes anonymous embedded structs as nested struct
// fields rather than promoted fields, so Manifest and legacy gob readers map
// through this flat adapter to stay wire-compatible without bumping onDiskFormat.
type gobSessionMeta struct {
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
	Remote        string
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

func (m SessionMeta) toGob() gobSessionMeta {
	return gobSessionMeta{
		ID:            m.ID,
		Harness:       m.Harness,
		Project:       m.Project,
		Path:          m.Path,
		Title:         m.Title,
		Started:       m.Started,
		Updated:       m.Updated,
		Ord:           m.Ord,
		Asked:         m.Asked,
		Touched:       m.Touched,
		Settled:       m.Settled,
		RanCommand:    m.RanCommand,
		Shared:        m.Shared,
		AgentTitle:    m.AgentTitle,
		SharedStarted: m.SharedStarted,
		SharedUpdated: m.SharedUpdated,
		Copies:        m.Copies,
		OrigID:        m.OrigID,
		RemoteID:      m.RemoteID,
		Kind:          m.Kind,
		Parent:        m.Parent,
		Agent:         m.Agent,
		Model:         m.Model,
		Tokens:        m.Tokens,
		ToolCalls:     m.ToolCalls,
		ToolErrors:    m.ToolErrors,
		Opening:       m.Opening,
		From:          m.From,
		Remote:        m.Remote,
		Lifecycle:     m.Lifecycle,
		LifecycleNote: m.LifecycleNote,
		LifecycleAt:   m.LifecycleAt,
		GaveUp:        m.GaveUp,
		Words:         m.Words,
		NoText:        m.NoText,
		Counted:       m.Counted,
		LastMsg:       m.LastMsg,
		TouchHits:     m.TouchHits,
		Hit:           m.Hit,
		Rules:         m.Rules,
		Revokes:       m.Revokes,
		Planted:       m.Planted,
	}
}

func (g gobSessionMeta) toSessionMeta() SessionMeta {
	return SessionMeta{
		ID:            g.ID,
		Harness:       g.Harness,
		Project:       g.Project,
		Path:          g.Path,
		Title:         g.Title,
		Started:       g.Started,
		Updated:       g.Updated,
		Ord:           g.Ord,
		Shared:        g.Shared,
		AgentTitle:    g.AgentTitle,
		SharedStarted: g.SharedStarted,
		SharedUpdated: g.SharedUpdated,
		Copies:        g.Copies,
		OrigID:        g.OrigID,
		RemoteID:      g.RemoteID,
		Kind:          g.Kind,
		Parent:        g.Parent,
		Agent:         g.Agent,
		Model:         g.Model,
		Tokens:        g.Tokens,
		ToolCalls:     g.ToolCalls,
		ToolErrors:    g.ToolErrors,
		From:          g.From,
		Remote:        g.Remote,
		Lifecycle:     g.Lifecycle,
		LifecycleNote: g.LifecycleNote,
		LifecycleAt:   g.LifecycleAt,
		NoText:        g.NoText,
		SessionWatermark: SessionWatermark{
			Counted: g.Counted,
			Words:   g.Words,
			LastMsg: g.LastMsg,
			Opening: g.Opening,
		},
		SessionDerived: SessionDerived{
			Asked:      g.Asked,
			Touched:    g.Touched,
			TouchHits:  g.TouchHits,
			Settled:    g.Settled,
			RanCommand: g.RanCommand,
			GaveUp:     g.GaveUp,
			Hit:        g.Hit,
			Rules:      g.Rules,
			Revokes:    g.Revokes,
			Planted:    g.Planted,
		},
	}
}

func toGobSessionMetaMap(in map[string]SessionMeta) map[string]gobSessionMeta {
	if in == nil {
		return nil
	}
	out := make(map[string]gobSessionMeta, len(in))
	for k, v := range in {
		out[k] = v.toGob()
	}
	return out
}

func fromGobSessionMetaMap(in map[string]gobSessionMeta) map[string]SessionMeta {
	if in == nil {
		return nil
	}
	out := make(map[string]SessionMeta, len(in))
	for k, v := range in {
		out[k] = v.toSessionMeta()
	}
	return out
}
