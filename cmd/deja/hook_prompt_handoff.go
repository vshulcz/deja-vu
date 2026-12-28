package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/usage"
)

// handoffPromptBudget is the packet's size when the prompt hook delivers it.
// The CLI's 6 KB is for a package that is the whole first prompt; here it rides
// beside what the person typed.
const (
	handoffPromptBudget = 4 << 10

	// promptHandoffHeadRecords and promptHandoffTailRecords keep marathon
	// session loads bounded when building a 4 KB prompt handoff packet.
	promptHandoffHeadRecords = 64
	promptHandoffTailRecords = 512
)

func sessionForPromptHandoff(dir string, s model.Session) (model.Session, bool, error) {
	harness := s.Harness
	if harness == "" && s.ID != "" {
		if meta, ok, err := index.FindMetaByID(dir, s.ID); err == nil && ok {
			harness = meta.Harness
		}
	}
	return index.FindHeadTailByIdentity(dir, harness, s.ID, promptHandoffHeadRecords, promptHandoffTailRecords)
}

// emitAskedHandoff answers the first prompt of a session that asks to carry on
// another session's work — "перенеси в opencode сессию claude <id>" — with that
// session's packet. On one machine 3 of 5 real switches between harnesses began
// this way, and the new agent then went looking for the session itself or the
// person built an export by hand.
//
// Only the first prompt, and only when the session is named or its harness is:
// guessed from timing and folder, a continuation fired 72 times for 2 real
// switches, because parallel work in one project is normal.
func emitAskedHandoff(dir string, input promptHookInput, asked, cwd string, plain bool, stdout io.Writer) bool {
	ask, ok := digest.HandoffIntent(asked)
	if !ok || isSpawnedReader(input.SessionID) || !firstPromptOf(dir, input.SessionID) {
		return false
	}
	self := askerLineageForHarness(dir, input.SessionID, input.TranscriptPath, input.Harness, input.ParentSessionID)
	src, found := askedHandoffSource(dir, ask, cwd, self)
	if !found {
		return false
	}
	key := "handoff:" + src.ID
	if alreadyInjected(dir, input.SessionID)[hookseenKey(key)] {
		return false
	}
	if len(src.Messages) == 0 {
		if full, ok, err := sessionForPromptHandoff(dir, src); err == nil && ok {
			src = full
		}
	}
	age := branchAgeLabel(src)
	body := "deja: this prompt names " + src.Harness + " session " + digest.Short(src.ID) +
		" (" + age + "); its state, packaged so this session can continue it:\n\n" +
		handoffPrompt(digest.Handoff(src, handoffPromptBudget))
	if dir != "" && input.SessionID != "" && key != "" && !hookengine.NewLedger(dir).ClaimOnce(input.SessionID, hookseenKey(key)) {
		return false
	}
	framed := sealRecallForSession(dir, input.SessionID, body)
	usage.RecordDigestFrom(dir, usage.KindHandoff, framed, input.SessionID, 1,
		rawSize([]model.Session{src}), nil, sessionProjects([]model.Session{src}), sessionIDs([]model.Session{src}))
	receipt := fitNote(fmt.Sprintf("deja — handed off %s session %s (%s)", src.Harness, digest.Short(src.ID), age))
	emitHandoffResponse(stdout, plain, framed, receipt)
	return true
}

func emitHandoffResponse(stdout io.Writer, plain bool, body, receipt string) {
	out := body
	if _, _, ok := hookengine.CutFrameHeader(strings.TrimSpace(body)); !ok {
		out = frameRecall(body)
	}
	if out == "" {
		return
	}
	if plain {
		if receipt != "" {
			fmt.Fprintln(stdout, receipt)
		}
		fmt.Fprintln(stdout, out)
		return
	}
	var resp sessionStartHookResponse
	resp.HookSpecificOutput.HookEventName = "UserPromptSubmit"
	resp.HookSpecificOutput.AdditionalContext = out
	resp.SystemMessage = receipt
	writePromptResponse(stdout, resp)
}

// firstPromptOf reports whether the session has said nothing before this
// prompt. A session the index has not seen yet is new; one it holds is new
// while it has at most the one user turn being answered now.
func firstPromptOf(dir, sid string) bool {
	if strings.TrimSpace(sid) == "" {
		return false
	}
	meta, ok, err := index.FindMetaByID(dir, sid)
	if err != nil {
		return false
	}
	if !ok {
		return true
	}
	if meta.Counted > promptHandoffHeadRecords {
		return false
	}
	s, ok, err := index.FindHeadTailByIdentity(dir, meta.Harness, meta.ID, promptHandoffHeadRecords, 0)
	if err != nil {
		return false
	}
	if !ok {
		return true
	}
	turns := 0
	for _, m := range s.Messages {
		if m.Role == "user" {
			turns++
		}
	}
	return turns <= 1
}

// askedHandoffSource resolves what the prompt named: an id first, then the
// newest session of the named harness in this project.
func askedHandoffSource(dir string, ask digest.HandoffAsk, cwd string, self map[string]bool) (model.Session, bool) {
	pol := policy.Load()
	for _, id := range ask.IDs {
		meta, ok, err := index.FindMetaByPrefixIn(dir, id, ask.Harness)
		if err != nil || !ok || self[meta.ID] || !metaVisible(pol, policy.ActivationAuto, meta) {
			continue
		}
		s, ok, err := index.FindHeadTailByIdentity(dir, meta.Harness, meta.ID, promptHandoffHeadRecords, promptHandoffTailRecords)
		if err != nil || !ok {
			continue
		}
		if kept, _ := policyFilterSessionsCounted(policy.ActivationAuto, []model.Session{s}); len(kept) > 0 {
			return kept[0], true
		}
	}
	if ask.Harness == "" {
		return model.Session{}, false
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	metas, _ := index.AllMetaShared(dir)
	var newestMeta index.SessionMeta
	primary, candidates := handoffProjectCandidates(dir, cwd, policy.ActivationAuto)
	for _, name := range candidates {
		for _, m := range metas {
			if !isHandoverMeta(m) || m.Harness != ask.Harness || self[m.ID] || !index.ProjectInScopeStrict(m.Project, name) {
				continue
			}
			if !metaVisible(pol, policy.ActivationAuto, m) {
				continue
			}
			if newestMeta.ID == "" || m.Updated.After(newestMeta.Updated) ||
				(m.Updated.Equal(newestMeta.Updated) && handoffMetaTieBreaks(m, newestMeta, primary)) {
				newestMeta = m
			}
		}
	}
	var newest model.Session
	if newestMeta.ID != "" {
		if s, ok, err := index.FindHeadTailByIdentity(dir, newestMeta.Harness, newestMeta.ID, promptHandoffHeadRecords, promptHandoffTailRecords); err == nil && ok && isHandoverSession(s) {
			if kept, _ := policyFilterSessionsCounted(policy.ActivationAuto, []model.Session{s}); len(kept) > 0 {
				newest = kept[0]
			}
		}
	}
	return newest, newest.ID != ""
}
