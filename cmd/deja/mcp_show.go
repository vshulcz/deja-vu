package main

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/evidence"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/usage"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

type mcpShowArgs struct {
	Session string     `json:"session"`
	Harness string     `json:"harness"`
	Project string     `json:"project"`
	Scope   string     `json:"scope"`
	Since   string     `json:"since"`
	Role    string     `json:"role"`
	Offset  mcpNumber  `json:"offset"`
	Limit   *mcpNumber `json:"limit"`
}

func (a mcpShowArgs) validate() error {
	if strings.TrimSpace(a.Session) == "" || strings.TrimSpace(a.Harness) == "" {
		return argErrorf("show requires harness and an exact session id in q")
	}
	if a.Role != "" && a.Role != model.RoleUser && a.Role != model.RoleAssistant {
		return argErrorf("show role must be user or assistant")
	}
	if a.Offset < 0 || mcpNumber(int(a.Offset)) != a.Offset {
		return argErrorf("show offset must be a nonnegative integer")
	}
	if a.Limit != nil && (*a.Limit < 1 || *a.Limit > 200 || mcpNumber(int(*a.Limit)) != *a.Limit) {
		return argErrorf("show limit must be an integer from 1 to 200")
	}
	scope, err := parseReadScope(a.Scope)
	if err != nil {
		return asArgError(err)
	}
	if scope == query.ScopeTeam || a.Since != "" {
		return argErrorf("omit team scope and since to read one indexed session")
	}
	return nil
}

func mcpShowTool(dir string, raw json.RawMessage, served *int) (string, error) {
	var a mcpShowArgs
	if err := decodeToolArgs("show", raw, &a); err != nil {
		return "", err
	}
	if err := a.validate(); err != nil {
		return "", err
	}
	if err := checkHarness(&a.Harness); err != nil {
		return "", asArgError(err)
	}
	if line := buildingNowForAgent(dir); line != "" {
		return frameRecall(line), nil
	}

	// A page is requested by exact identity. Never fall back to the newest
	// prefix match, or let a previous page grant access to the next one.
	s, found, err := index.FindByIdentity(dir, a.Harness, a.Session)
	if err != nil {
		return "", err
	}
	pol := policy.Load()
	if !found || s.ID != a.Session || s.Harness != a.Harness || sources.HarnessExcluded(s.Harness) ||
		sources.ExcludedProject(s.Project) || pol.Ignored(s.Path, s.Project) || !policyAllowsProject(pol, policy.ActivationMCP, s.Project) {
		return "", argErrorf("session unavailable for show")
	}
	if allowed := allowedProjectsForQuery(dir, a.Harness, a.Project); len(allowed) > 0 && !projectInAny(s.Project, allowed) {
		return "", argErrorf("session unavailable for show")
	}
	cwd, _ := resolveQueryScope(QueryScopeInput{CWD: howCwd(), Activation: policy.ActivationMCP})
	index.MarkUserRules(dir, &s, cwd.Projects)
	lead := ""
	if line := manualIndexLine(dir); line != "" {
		lead = line + "\n\n"
	}
	page, err := a.dialogue(s, contextMCPBudget-recallFrameOverhead-len(lead), clippedMessageNote(dir, s) != "")
	if err != nil {
		return "", err
	}
	text := lead + sealRecallForMCP(dir, frameRecall(page))
	if served != nil {
		*served = 1
	}
	var rawBytes int64
	if a.Offset == 0 {
		rawBytes = rawSize([]model.Session{s})
	}
	usage.RecordServedFromInto(dir, usage.KindShow, text, mcpConnID(), 1, rawBytes, []string{s.ID}, projectsOf(s), pol.Describe(policy.ActivationMCP))
	return text, nil
}

type dialoguePage struct {
	Session          string            `json:"session"`
	Origin           string            `json:"origin"`
	Updated          time.Time         `json:"updated,omitzero"`
	PromptLog        bool              `json:"prompt_log,omitempty"`
	ClippingRecorded bool              `json:"clipping_recorded,omitempty"`
	Messages         []json.RawMessage `json:"messages"`
	NextOffset       *int              `json:"next_offset"`
}

type dialogueRow struct {
	Index      int       `json:"index"`
	Role       string    `json:"role"`
	Time       time.Time `json:"time,omitzero"`
	Text       string    `json:"text"`
	ByteOffset int       `json:"byte_offset,omitempty"`
	More       bool      `json:"more,omitempty"`
}

const maxDialogueRow = 7 << 10

// A JSON escape takes at most six bytes per input byte. Reserve 256 for
// the index, role, timestamp and field names. Fall back to fragment on
// invalid timestamps so a skipped row still reports its marshaling error.
func singleDialogueRow(text string, stamp time.Time) bool {
	if text == "" || len(text) > (maxDialogueRow-256)/6 || !utf8.ValidString(text) {
		return false
	}
	var buf [len(time.RFC3339Nano)]byte
	_, err := stamp.AppendText(buf[:0])
	return err == nil
}

// Use the same boundaries regardless of limit and space left on this page.
// Otherwise changing the page size could skip part of a long message.
func (r *dialogueRow) fragment(text string) (json.RawMessage, error) {
	// Leave room for the page envelope. JSON escapes can make the encoded
	// row much larger than its UTF-8 text.
	for n := min(len(text), maxDialogueRow); n > 0; {
		r.Text = utf8cut.Bytes(text, n)
		if r.Text == "" {
			// A combining sequence can exceed a whole page. In that case
			// defer just the incomplete rune to the following fragment.
			r.Text = strings.ToValidUTF8(text[:n], "")
			if r.Text == "" {
				break
			}
		}
		r.More = len(r.Text) < len(text)
		data, err := json.Marshal(r)
		if err != nil {
			return nil, err
		}
		if len(data) <= maxDialogueRow {
			return data, nil
		}
		// Estimate the next cut from the measured expansion, leaving room
		// for fields that stay the same size when the text gets shorter.
		n = len(r.Text) * (maxDialogueRow - 256) / len(data)
	}
	return nil, errors.New("show: cannot fit a message fragment")
}

func showText(s model.Session, m model.Message) string {
	// Scrub individually: a hidden message must leave a gap in the original
	// CLI positions, not renumber everything after it.
	s.Messages = []model.Message{m}
	search.ScrubMessages(&s)
	if len(s.Messages) == 0 {
		return ""
	}
	return showQuotedText(s.Messages[0].Text)
}

func showQuotedText(text string) string {
	text = neutralizeFrameMarkers(search.SafeText(text))
	return strings.ReplaceAll(text, evidence.LabelUserRule, "Quoted user: ")
}

func (a mcpShowArgs) dialogue(s model.Session, budget int, clipped bool) (string, error) {
	s.SetSource("")
	page := dialoguePage{
		Session:          showQuotedText(s.Key()),
		Origin:           s.Source.Origin,
		Updated:          s.Updated,
		PromptLog:        (s.Harness == "claude" || s.Harness == "codex" || s.Harness == "trae") && sources.IsPromptLog(s.Path),
		ClippingRecorded: clipped,
		Messages:         []json.RawMessage{},
	}
	empty, err := json.Marshal(page)
	if err != nil {
		return "", err
	}
	// Reserve digits for the continuation, and one comma per row.
	room := budget - len(empty) - 20
	limit := 50
	if a.Limit != nil {
		limit = int(*a.Limit)
	}
	pos := 0
rows:
	for i, m := range s.Messages {
		if (m.Role != model.RoleUser && m.Role != model.RoleAssistant) || (a.Role != "" && m.Role != a.Role) {
			continue
		}
		text := showText(s, m)
		if pos < int(a.Offset) && singleDialogueRow(text, m.Time) {
			pos++
			continue
		}
		row := dialogueRow{Index: i, Role: m.Role, Time: m.Time}
		for len(text) > 0 {
			data, partErr := row.fragment(text)
			if partErr != nil {
				return "", partErr
			}
			if pos >= int(a.Offset) {
				if len(page.Messages) == limit || len(data)+1 > room {
					page.NextOffset = &pos
					break rows
				}
				page.Messages = append(page.Messages, data)
				room -= len(data) + 1
			}
			pos++
			row.ByteOffset += len(row.Text)
			text = text[len(row.Text):]
		}
	}
	body, err := json.Marshal(page)
	if err != nil {
		return "", err
	}
	if len(body) > budget || (len(page.Messages) == 0 && page.NextOffset != nil) {
		return "", errors.New("show: page exceeds byte budget")
	}
	return string(body), nil
}
