package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/team"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func activeMCPTeamAlertState() *mcpTeamAlertState {
	if sess := currentMCPClientSession(); sess != nil {
		return &sess.teamAlert
	}
	return &mcpDefaultTeamAlert
}

func resetMCPTeamAlertForTest() {
	mcpDefaultTeamAlert.mu.Lock()
	mcpDefaultTeamAlert.dir = ""
	mcpDefaultTeamAlert.sent = false
	mcpDefaultTeamAlert.mu.Unlock()
	if sess := currentMCPClientSession(); sess != nil {
		sess.teamAlert.mu.Lock()
		sess.teamAlert.dir = ""
		sess.teamAlert.sent = false
		sess.teamAlert.mu.Unlock()
	}
}

func isMCPTeamAlertSent(dir string) bool {
	st := activeMCPTeamAlertState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.dir == dir && st.sent
}

func claimMCPTeamAlertOnce(dir string) bool {
	st := activeMCPTeamAlertState()
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.dir == dir && st.sent {
		return false
	}
	st.dir = dir
	st.sent = true
	return true
}

func hasActiveHookSession(dir string) bool {
	if dir == "" {
		return false
	}
	cutoff := time.Now().UTC().Add(-liveSessionWindow)
	for _, when := range readLiveSessions(dir) {
		if !when.Before(cutoff) {
			return true
		}
	}
	if info, err := os.Stat(hookseenPath(dir)); err == nil && info.Size() > 0 && time.Since(info.ModTime()) <= liveSessionWindow {
		return true
	}
	return false
}

func extractMCPCallModeAndCWD(name string, raw json.RawMessage) (mode, scope, cwd, project string) {
	var parsed struct {
		Mode    string `json:"mode"`
		Scope   string `json:"scope"`
		CWD     string `json:"cwd"`
		Project string `json:"project"`
	}
	_ = json.Unmarshal(raw, &parsed)
	if name != "deja" {
		mode = strings.ToLower(strings.TrimSpace(name))
	} else {
		mode = strings.ToLower(strings.TrimSpace(parsed.Mode))
		if mode == "" {
			mode = inferAutoMCPMode(raw)
		}
	}
	cwd = strings.TrimSpace(parsed.CWD)
	if cwd == "" {
		cwd = howCwd()
	}
	return mode, strings.ToLower(strings.TrimSpace(parsed.Scope)), cwd, strings.TrimSpace(parsed.Project)
}

func maybePrependMCPTeamAlert(dir, name string, raw json.RawMessage, out string) string {
	if dir == "" || strings.TrimSpace(out) == "" || vault.IsLocked(dir) {
		return out
	}
	if isMCPTeamAlertSent(dir) {
		return out
	}
	mode, scope, cwd, project := extractMCPCallModeAndCWD(name, raw)
	if mode == "remember" || scope == "personal" {
		return out
	}
	if mode == "orient" {
		claimMCPTeamAlertOnce(dir)
		return out
	}
	if strings.TrimSpace(cwd) == "" && strings.TrimSpace(project) == "" {
		return out
	}
	if hasActiveHookSession(dir) {
		return out
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil || len(cfg.Teams) == 0 {
		return out
	}
	res, err := index.QueryTeamCards(context.Background(), dir, index.TeamQueryOptions{
		Scope:             query.ScopeTeam,
		Mode:              "orient",
		RepoDir:           cwd,
		Project:           project,
		IncludeUnverified: false,
		Limit:             3,
	})
	if err != nil || len(res.Hits) == 0 {
		return out
	}
	if !claimMCPTeamAlertOnce(dir) {
		return out
	}
	top := res.Hits[0].Card
	shortID := shortTeamCardID(top.ID)
	proj := strings.TrimSpace(top.ProjectKey)
	if proj == "" {
		proj = "this repo"
	}
	alertLine := fmt.Sprintf(
		"[team alert] %d active team card(s) in %s — top [%s] %s (team:%s); run orient or context team:%s",
		max(res.Total, len(res.Hits)),
		search.SafeLine(proj),
		top.Kind,
		search.SafeLine(top.Summary),
		shortID,
		shortID,
	)
	if idx := strings.Index(out, recallRuleFrameHeader); idx >= 0 {
		pos := idx + len(recallRuleFrameHeader)
		return out[:pos] + alertLine + "\n\n" + out[pos:]
	}
	if idx := strings.Index(out, recallFrameHeader); idx >= 0 {
		pos := idx + len(recallFrameHeader)
		return out[:pos] + alertLine + "\n\n" + out[pos:]
	}
	return frameRecall(alertLine) + "\n\n" + out
}
