package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/usage"
)

// This is one delivery per compaction, shared by the existing hook surfaces.
// The budget includes the untrusted-history frame and trailing newline.
const compactionRecoveryBytes = 2800

func compactionWorkspace(cwd string) string {
	path, err := filepath.Abs(hookCWD(cwd))
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	return filepath.Clean(path)
}

func compactionUsageKey(s index.CompactionState) usage.CompactionKey {
	return usage.CompactionKey{
		Session: shortHash(s.SessionID), Workspace: shortHash(s.Workspace),
		Revision: strconv.FormatUint(s.Revision, 10) + ":" + s.CapturedAt.UTC().Format(time.RFC3339Nano),
	}
}

// captureCompaction reads only the transcript named by the host. It never
// guesses another session or waits for a history rebuild on the hook path. It
// returns the state this compaction stored, and false when it stored none.
func captureCompaction(dir string, input precompactHookInput) (index.CompactionState, bool) {
	return captureCompactionWithTx(nil, dir, input)
}

// compactionSource reads what the host named: a transcript file, the turns it
// handed over in the payload, or a session in a store deja reads by its id.
// The second string is the failure reason, empty on success.
func compactionSource(input precompactHookInput, workspace string) (sources.CompactionTranscript, string, usage.CompactionFailure) {
	var (
		transcript   sources.CompactionTranscript
		err          error
		defaultStage string
	)
	sourceTag := compactionSourceToken(input)
	// MiniMax Code gives hooks a temporary Claude-compatible projection of
	// the session as transcript_path and deletes it after the call. Its own
	// store, read by the session id, is the record.
	if input.Harness == "mcode" {
		input.TranscriptPath = ""
	}
	switch {
	case input.TranscriptPath != "":
		defaultStage = "read_file"
		transcript, err = readCompactionFile(input, workspace)
	case len(input.Messages) > 0:
		defaultStage = "read_messages"
		transcript, err = sources.ReadCompactionMessages(input.Harness, input.SessionID, workspace, input.Messages)
	case input.Harness != "":
		defaultStage = "read_store"
		transcript, err = sources.ReadCompactionStore(input.Harness, input.SessionID)
		if errors.Is(err, sources.ErrUnsupportedCompactionTranscript) && !input.noStoreScan {
			defaultStage = "read_session"
			transcript, err = sources.ReadCompactionSession(input.Harness, input.SessionID, "", workspace)
		}
	case sources.MuseSessionPath(input.SessionID) != "":
		// Muse names neither a transcript nor itself; its log is found by
		// the session id, and the reader holds it to the log's own stream.
		defaultStage = "read_store"
		transcript, err = sources.ReadCompactionStore("muse", input.SessionID)
	default:
		return transcript, "missing_transcript", usage.CompactionFailure{Stage: "select_source", Source: sourceTag}
	}
	if err != nil {
		reason, detail := classifyCompactionError(err, defaultStage, sourceTag)
		return transcript, reason, detail
	}
	return transcript, "", usage.CompactionFailure{}
}

func compactionSourceToken(input precompactHookInput) string {
	switch {
	case strings.TrimSpace(input.TranscriptPath) != "":
		owner := sources.CompactionTranscriptHarness(input.TranscriptPath)
		if owner == "" {
			owner = strings.TrimSpace(input.Harness)
		}
		if owner == "" {
			owner = "file"
		}
		return owner + ":" + shortHash(filepath.Clean(input.TranscriptPath))
	case len(input.Messages) > 0:
		h := strings.TrimSpace(input.Harness)
		if h == "" {
			h = "payload"
		}
		return h + ":messages"
	case strings.TrimSpace(input.Harness) != "":
		return strings.TrimSpace(input.Harness) + ":" + shortHash(input.SessionID)
	case strings.TrimSpace(input.SessionID) != "":
		return "session:" + shortHash(input.SessionID)
	default:
		return ""
	}
}

func classifyCompactionError(err error, defaultStage, sourceTag string) (string, usage.CompactionFailure) {
	stage := defaultStage
	var stageErr *sources.CompactionStageError
	if errors.As(err, &stageErr) && stageErr.Stage != "" {
		stage = stageErr.Stage
	}
	detail := usage.CompactionFailure{
		Stage:   stage,
		OSError: compactionOSErrorCode(err),
		Source:  sourceTag,
	}
	var changing *sources.TranscriptChangingError
	if errors.As(err, &changing) {
		same := changing.SameFile
		detail.SameFile = &same
		detail.BeforeSize = changing.BeforeSize
		detail.AfterSize = changing.AfterSize
		detail.MTimeDeltaMS = changing.AfterMTime.Sub(changing.BeforeMTime).Milliseconds()
		detail.ReadMS = changing.ReadMS
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "transcript_missing", detail
	case errors.Is(err, os.ErrPermission):
		return "transcript_permission_denied", detail
	case errors.Is(err, sources.ErrTranscriptChanging):
		return "transcript_changing", detail
	case errors.Is(err, sources.ErrTranscriptIdentity):
		return "transcript_identity_mismatch", detail
	case errors.Is(err, sources.ErrUnsupportedCompactionTranscript):
		return "transcript_unsupported", detail
	case errors.Is(err, sources.ErrTranscriptLineTooLarge):
		return "transcript_line_too_large", detail
	case stage == "parse_session" || stage == "scan_tool_calls" || stage == "read_messages":
		return "transcript_parse_error", detail
	default:
		return "transcript_unavailable", detail
	}
}

func compactionOSErrorCode(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno { //nolint:exhaustive // default formats any unlisted errno value
		case syscall.ENOENT:
			return "ENOENT"
		case syscall.EACCES:
			return "EACCES"
		case syscall.EPERM:
			return "EPERM"
		case syscall.EISDIR:
			return "EISDIR"
		case syscall.ENOTDIR:
			return "ENOTDIR"
		case syscall.EINVAL:
			return "EINVAL"
		case syscall.EIO:
			return "EIO"
		case syscall.EBUSY:
			return "EBUSY"
		case syscall.EMFILE:
			return "EMFILE"
		case syscall.ENFILE:
			return "ENFILE"
		default:
			return "errno_" + strconv.Itoa(int(errno))
		}
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "ENOENT"
	case errors.Is(err, os.ErrPermission):
		return "EACCES"
	case errors.Is(err, os.ErrClosed):
		return "ECLOSED"
	default:
		return ""
	}
}

// compactionTailHarnesses are the formats ReadCompactionTranscript reads from a
// bounded tail with byte offsets, which the compaction-to-edit metric needs.
// TRAE CLI is not one of them: its rollout opens with Codex's session_meta,
// but 0.207 writes turns as history_mutation records the Codex parser does not
// read, and a live /compact captured nothing (transcript_unavailable).
var compactionTailHarnesses = map[string]bool{
	"claude":       true,
	"codex":        true,
	"codebuddy":    true,
	"qoder":        true,
	"cherrystudio": true,
}

// readCompactionFile reads the transcript the host named. Claude, Codex and
// CodeBuddy files go through the bounded tail reader; any other store's file,
// or one that reader does not recognise, is read by the parser that indexes
// it, under the id the host gave.
func readCompactionFile(input precompactHookInput, workspace string) (sources.CompactionTranscript, error) {
	owner := sources.CompactionTranscriptHarness(input.TranscriptPath)
	if owner == "" || compactionTailHarnesses[owner] {
		transcript, err := sources.ReadCompactionTranscript(input.TranscriptPath, input.SessionID)
		if !errors.Is(err, sources.ErrUnsupportedCompactionTranscript) {
			return transcript, err
		}
	}
	return sources.ReadCompactionSession(input.Harness, input.SessionID, input.TranscriptPath, workspace)
}

// catchUpCompaction captures a compaction the host only shows after the fact.
// Gemini CLI fires PreCompress on every attempt, compacting or not, and has no
// hook after one; its transcript keeps the old turns and records the rewrite,
// so the next prompt finds it there. A compaction already stored is left alone,
// which keeps its packet delivered once.
func catchUpCompaction(dir string, input precompactHookInput) {
	seenKey := onceDigestKey("compaction-seen:" + input.SessionID)
	seenMap := loadSeen(dir).injected(seenKey)
	catchUpCompactionWith(dir, input, func() (sources.CompactionTranscript, bool, error) {
		return sources.ReadGeminiCompactionIfNew(input.TranscriptPath, input.SessionID, func(fp string) bool {
			return seenMap["compaction-seen:"+shortHash(fp)]
		})
	})
}

// catchUpZCodeCompaction does it for ZCode, whose hooks have no compaction
// event and whose database keeps the summarised turns. The payload says it is
// ZCode's by the temp transcript ZCode writes for every hook call.
func catchUpZCodeCompaction(dir string, input precompactHookInput) {
	if !sources.ZCodeHookTranscript(input.TranscriptPath) {
		return
	}
	input.TranscriptPath = sources.ZCodeDB()
	seenKey := onceDigestKey("compaction-seen:" + input.SessionID)
	seenMap := loadSeen(dir).injected(seenKey)
	catchUpCompactionWith(dir, input, func() (sources.CompactionTranscript, bool, error) {
		return sources.ReadZCodeCompactionIfNew(input.SessionID, func(fp string) bool {
			return seenMap["compaction-seen:"+shortHash(fp)]
		})
	})
}

// catchUpCompactionWith is the same for a host whose transcript marks the
// compaction its own way: Antigravity writes a CHECKPOINT step.
func catchUpCompactionWith(dir string, input precompactHookInput, read func() (sources.CompactionTranscript, bool, error)) {
	if input.SessionID == "" || input.TranscriptPath == "" || recallIsOff() {
		return
	}
	transcript, found, err := read()
	if err != nil || !found {
		return
	}
	// Seen is kept apart from the session's own ledger, which the capture
	// below clears: a compaction whose capture failed must not clear it again
	// on every prompt after.
	seenKey, seen := onceDigestKey("compaction-seen:"+input.SessionID), "compaction-seen:"+shortHash(transcript.Fingerprint)
	seenTx, releaseSeenLock, _ := openHookseenTx(dir)
	defer releaseSeenLock()
	if (strings.TrimSpace(dir) != "" && !seenTx.Owned()) || seenTx.Load().Injected(seenKey)[seen] {
		return
	}
	workspace := compactionWorkspace(hookProjectPath(input.CWD, input.WorkspaceRoots))
	if state, ok, err := index.Compaction(dir, input.SessionID, workspace); err == nil && ok && state.SourceDigest == transcript.Fingerprint {
		return
	}
	seenTx.RecordIDs(seenKey, seen)
	// The same bookkeeping a PreCompact does: what this session was shown is
	// gone from its window, so recall may show it again.
	seenTx.ForgetSessions(input.SessionID, compactionFailureKey(input.SessionID))
	captureCompactionFromWith(seenTx, dir, input, func(string) (sources.CompactionTranscript, string, usage.CompactionFailure) {
		return transcript, "", usage.CompactionFailure{}
	})
}

func captureCompactionWithTx(seenTx *hookengine.SeenTx, dir string, input precompactHookInput) (index.CompactionState, bool) {
	return captureCompactionFromWith(seenTx, dir, input, func(workspace string) (sources.CompactionTranscript, string, usage.CompactionFailure) {
		return compactionSource(input, workspace)
	})
}

func captureCompactionFromWith(seenTx *hookengine.SeenTx, dir string, input precompactHookInput, read func(workspace string) (sources.CompactionTranscript, string, usage.CompactionFailure)) (index.CompactionState, bool) {
	if input.SessionID == "" {
		return index.CompactionState{}, false
	}
	workspace := compactionWorkspace(hookProjectPath(input.CWD, input.WorkspaceRoots))
	blockOldPacket := func() {
		key, tok := compactionFailureKey(input.SessionID), compactionUnavailableToken(workspace)
		if seenTx != nil {
			seenTx.RecordIDs(key, tok)
			return
		}
		hookengine.NewLedger(dir).RecordIDs(key, tok)
	}
	pol := policy.Load()
	if recallIsOff() || workspace == "" || !pol.Allows(policy.ActivationAuto, workspace) || pol.Ignored(input.TranscriptPath, workspace) {
		blockOldPacket()
		return index.CompactionState{}, false
	}
	failure := func(reason string, detail usage.CompactionFailure) {
		// Precompact cleared delivery marks before this attempt. Preserve a
		// failure mark in that same ledger so an older successful packet cannot
		// masquerade as the state of this compaction, even if the index is busy.
		blockOldPacket()
		usage.RecordCompactionCapture(dir, usage.CompactionCapture{
			Key:     usage.CompactionKey{Session: shortHash(input.SessionID), Workspace: shortHash(workspace)},
			Error:   reason,
			Failure: detail,
		})
	}
	now := time.Now().UTC()
	transcript, reason, detail := read(workspace)
	if reason != "" {
		failure(reason, detail)
		return index.CompactionState{}, false
	}
	if transcript.Workspace == "" || compactionWorkspace(transcript.Workspace) != workspace {
		failure("workspace_mismatch", usage.CompactionFailure{Stage: "verify_workspace", Source: compactionSourceToken(input)})
		return index.CompactionState{}, false
	}
	// Each capture reads its store beside the registry; what a parse switch
	// keeps out of the index stays out of the packet too.
	transcript.Session = sources.ParseSwitched(transcript.Session)
	// A host that saves the message deja answered with its recall in it
	// (CodeWhale's message_submit, Amp's agent.start) keeps the person's words
	// in front of the block; the block alone would make the turn noise.
	for i, m := range transcript.Session.Messages {
		if m.Role == "user" && strings.Contains(m.Text, "<deja-recall>") {
			transcript.Session.Messages[i].Text = digest.StripHarnessBlocks(m.Text)
		}
	}
	data := digest.ExtractCompactionContext(transcript.Session, digest.ExtractOptions{
		Workspace:        workspace,
		SkipHeadMessages: transcript.SkipHeadMessages,
		OutputVerdict:    compactionOutputVerdict,
	})
	withCommandOutcomes(&data, transcript.Session)
	data.Truncated = data.Truncated || transcript.Truncated
	data.Freshness = compactionFreshness(workspace)
	reconcileCommittedInFlight(workspace, &data)
	// The list the last compaction of this session left, so what it held
	// stays until this segment closes it. The stored state is replaced below,
	// which is what makes each line's age count compactions.
	var prev []model.ContextCarry
	carryMsgs := transcript.Session.Messages
	if transcript.SkipHeadMessages > 0 {
		if transcript.SkipHeadMessages < len(carryMsgs) {
			carryMsgs = carryMsgs[transcript.SkipHeadMessages:]
		} else {
			carryMsgs = nil
		}
	}
	carryMsgs = digest.WithoutTrailingHostSummary(carryMsgs)
	tailSession := transcript.Session
	tailSession.Messages = carryMsgs
	if last, found, err := index.Compaction(dir, input.SessionID, workspace); err == nil && found {
		prevGoal := last.Data.Goal
		if prevGoal.Text == "" {
			prevGoal = last.Data.Objective
		}
		epochReset := digest.DetectEpochReset(prevGoal, last.Data.Modified, tailSession)
		if !epochReset {
			prev = last.Data.Carry
		} else {
			for _, item := range last.Data.Carry {
				if item.Kind == "awaiting" || (item.Kind == "open" && item.Age < 2) {
					prev = append(prev, item)
				}
			}
			data.Goal = model.ContextFact{}
		}
		// A transcript read from its tail may no longer reach the turn that
		// stated the rules or the first request; the last packet still has them.
		if len(last.Data.Rules) > 0 {
			data.Rules = digest.ExtractStandingRules(transcript.Session, last.Data.Rules)
		}
		if !epochReset {
			if prevGoal.Text != "" && (transcript.Truncated || data.Goal.Text == "") &&
				!strings.EqualFold(strings.TrimSpace(prevGoal.Text), strings.TrimSpace(data.Objective.Text)) {
				data.Goal = prevGoal
			}
			data.DeadEnds = digest.MergeDeadEnds(last.Data.DeadEnds, data.DeadEnds, tailSession)
		}
	}
	data.Carry = digest.ExtractCarry(carryMsgs, prev)
	digest.SyncCheckpointCarry(&data)
	compactedThrough := time.Time{}
	for _, m := range transcript.Session.Messages {
		if !m.Time.IsZero() && !m.Time.After(now) && m.Time.After(compactedThrough) {
			compactedThrough = m.Time
		}
	}
	if compactedThrough.IsZero() {
		compactedThrough = now
	}
	saved, err := index.PutCompaction(dir, index.CompactionState{
		SessionID: input.SessionID, Harness: transcript.Harness, Workspace: workspace,
		Project: transcript.Session.Project, TranscriptPath: transcript.Path,
		SourceDigest: transcript.Fingerprint, SourceHeaderFingerprint: transcript.HeaderFingerprint,
		SourceBoundaryFingerprint: transcript.BoundaryFingerprint,
		SourceSize:                transcript.SourceSize, SourceMTime: transcript.SourceMTime,
		LastToolCallID: transcript.LastToolID, CapturedAt: now, CompactedThrough: compactedThrough, Data: data,
	})
	if err != nil {
		failure("storage_unavailable", usage.CompactionFailure{
			Stage:   "put_compaction",
			OSError: compactionOSErrorCode(err),
			Source:  compactionSourceToken(input),
		})
		return index.CompactionState{}, false
	}
	if saved.CapturedAt.Equal(now) {
		capture := usage.CompactionCapture{Key: compactionUsageKey(saved), ToolCalls: len(transcript.ToolCalls)}
		if !transcript.MetricComplete {
			capture.Error = "incomplete_transcript"
			if !transcript.HasOffsets() {
				capture.Error = "no_offsets"
			}
		}
		usage.RecordCompactionCapture(dir, capture)
	}
	return saved, true
}

func compactionOutputVerdict(out string) string {
	if _, friction := index.FrictionLine(firstFrictionLine(out)); friction {
		return "failed"
	}
	return sources.RunOutputVerdict(out)
}

var compactionExitRE = regexp.MustCompile(`(?:→|->)\s*exit\s+[0-9]+\b`)

// withCommandOutcomes says how each recorded command went.
//
// The packet's own rule reads an exit marker out of the command text, which is
// what codex and opencode append and Claude does not: on a transcript where the
// suite failed and then passed, both commands arrived as "[recorded]", so a
// resuming agent could not tell whether the work was green when it was
// interrupted — which is the first thing it needs to know.
//
// The output is already in the transcript, one record after the command. Whether
// that output is a failure is a question the store answers in one place
// (index.FrictionLine, the same rule behind `deja friction` and the fix pairs),
// and digest cannot import index — so the pairing happens here, where both are
// in reach, rather than as a second copy of the recogniser (the drift #3473 was
// about).
//
// Newest wins: a command that failed and was then re-run green keeps the green
// outcome, because the packet carries one entry per command and the state at
// capture is what a resuming agent is owed.
func withCommandOutcomes(data *model.CompactionContext, s model.Session) {
	if len(data.Tests) == 0 {
		return
	}
	byCmdKey := map[string]string{}
	byExactKey := map[string]string{}
	pendingKey := ""
	pendingTime := time.Time{}
	pendingVerdict := ""
	flush := func() {
		if pendingKey == "" {
			return
		}
		delete(byCmdKey, pendingKey)
		if pendingVerdict != "" {
			byCmdKey[pendingKey] = pendingVerdict
			if !pendingTime.IsZero() {
				byExactKey[pendingKey+"|"+pendingTime.UTC().Format(time.RFC3339Nano)] = pendingVerdict
			}
		}
		pendingKey = ""
		pendingTime = time.Time{}
		pendingVerdict = ""
	}
	// Every output record that follows a command before anything else is that
	// command's: Grok files a call's title and description as records of their
	// own ahead of its output, and pairing the first alone read a failed run
	// as passed. Non-verdict output stays unresolved ("recorded").
	for _, m := range s.Messages {
		switch m.Role {
		case sources.RoleCommand:
			flush()
			pendingKey = compactionCommandKey(m.Text)
			pendingTime = m.Time
		case sources.RoleToolOutput:
			if pendingKey == "" {
				continue
			}
			switch compactionOutputVerdict(m.Text) {
			case "failed":
				pendingVerdict = "failed"
			case "passed":
				if pendingVerdict != "failed" {
					pendingVerdict = "passed"
				}
			}
		default:
			flush()
		}
	}
	flush()
	for i := range data.Tests {
		if data.Tests[i].Outcome != "recorded" {
			continue
		}
		cmdKey := compactionCommandKey(data.Tests[i].Command)
		if !data.Tests[i].Provenance.At.IsZero() {
			if got, ok := byExactKey[cmdKey+"|"+data.Tests[i].Provenance.At.UTC().Format(time.RFC3339Nano)]; ok {
				data.Tests[i].Outcome = got
			}
			continue
		}
		if got, ok := byCmdKey[cmdKey]; ok {
			data.Tests[i].Outcome = got
		}
	}
}

// compactionCommandKey matches a command in the packet to the same command in the
// transcript: the packet's copy is trimmed and may carry the prompt marker a
// harness stored it with.
func compactionCommandKey(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	cmd = strings.TrimPrefix(cmd, "$ ")
	if loc := compactionExitRE.FindStringIndex(cmd); loc != nil {
		cmd = cmd[:loc[0]]
	}
	return strings.Join(strings.Fields(cmd), " ")
}

// firstFrictionLine is the line of a command's output that names a failure, if
// any: a failing run says so on one line and prints many.
func firstFrictionLine(out string) string {
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if _, friction := index.FrictionLine(line); friction {
			return line
		}
	}
	return ""
}

func compactionRecovery(dir, sessionID, cwd string) (index.CompactionState, string) {
	if recallIsOff() || sessionID == "" {
		return index.CompactionState{}, ""
	}
	state, found, err := index.Compaction(dir, sessionID, compactionWorkspace(cwd))
	if err != nil || !found {
		return index.CompactionState{}, ""
	}
	pol := policy.Load()
	if !policyAllowsProject(pol, policy.ActivationAuto, state.Project) || pol.Ignored(state.TranscriptPath, state.Workspace) {
		return index.CompactionState{}, ""
	}
	ledger := loadSeen(dir)
	if ledger.injected(sessionID)[compactionDeliveryToken(state)] ||
		ledger.injected(compactionFailureKey(sessionID))[compactionUnavailableToken(state.Workspace)] {
		return index.CompactionState{}, ""
	}
	current := compactionFreshness(state.Workspace)
	captured := state.Data.Freshness
	switch {
	case current.Error != "":
		state.Data.Freshness.Error = current.Error
	case captured.Error != "" || captured.WorktreeState == "":
		state.Data.Freshness.Error = "Capture could not verify repository state. Revalidate conclusions and relevant tests."
	case current.Head != captured.Head || current.Branch != captured.Branch || current.WorktreeState != captured.WorktreeState:
		state.Data.Freshness.Error = "Repository changed since compaction. Revalidate conclusions and rerun relevant tests."
	}
	budget := compactionRecoveryBytes - recallFrameOverhead - 1
	radar := compactionExperienceRadarBlockWithSeen(dir, experienceAllowedProjectsIn(dir, state.Workspace, pol), state.Data, ledger.injected(radarSeenLedgerKey(sessionID)), activeExcludeIDs(dir, sessionID)...)
	renderBudget := budget
	if radar != "" {
		if reserve := len(radar) + 2; renderBudget > reserve {
			renderBudget -= reserve
		}
	}
	packet := digest.RenderCompactionContext(state.Data, renderBudget)
	if radar != "" {
		switch {
		case packet == "" && len(radar) <= budget:
			packet = radar
		case packet != "" && len(packet)+2+len(radar) <= budget:
			packet += "\n\n" + radar
		}
	}
	return state, frameRecall(packet)
}

func compactionDeliveryToken(s index.CompactionState) string {
	key := compactionUsageKey(s)
	return "compaction:" + shortHash(key.Workspace+":"+key.Revision)
}

func compactionUnavailableToken(workspace string) string {
	return "compaction-unavailable:" + shortHash(workspace)
}

func compactionFailureKey(sessionID string) string {
	return onceDigestKey("compaction:" + sessionID)
}

// emitCompactionRecovery marks a packet delivered only after the write
// succeeds, so a closed output pipe does not consume the next recovery.
func emitCompactionRecovery(dir, sessionID, cwd, event string, shape hookToolShape, stdout io.Writer) (bool, error) {
	if _, packet := compactionRecovery(dir, sessionID, cwd); packet == "" {
		return false, nil
	}
	seenTx, releaseSeenLock, _ := openHookseenTx(dir)
	defer releaseSeenLock()
	return emitCompactionRecoveryLocked(seenTx, dir, sessionID, cwd, event, shape, stdout)
}

func emitCompactionRecoveryLocked(seenTx *hookengine.SeenTx, dir, sessionID, cwd, event string, shape hookToolShape, stdout io.Writer) (bool, error) {
	if strings.TrimSpace(dir) != "" && seenTx != nil && !seenTx.Owned() {
		return false, nil
	}
	state, packet := compactionRecovery(dir, sessionID, cwd)
	if packet == "" {
		return false, nil
	}
	var out []byte
	var err error
	switch shape { //nolint:exhaustive // Claude and any newer shape take the envelope in default
	case hookToolPlain:
		out = []byte(packet)
	case hookToolCrush:
		out, err = json.Marshal(struct {
			Version int    `json:"version"`
			Context string `json:"context"`
		}{1, packet})
	case hookToolCopilot:
		out, err = json.Marshal(struct {
			AdditionalContext string `json:"additionalContext"`
		}{packet})
	default:
		var response sessionStartHookResponse
		response.HookSpecificOutput.HookEventName = event
		response.HookSpecificOutput.AdditionalContext = packet
		out, err = json.Marshal(response)
	}
	if err != nil {
		return false, err
	}
	out = append(out, '\n')
	n, err := stdout.Write(out)
	if err == nil && n != len(out) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return true, err
	}
	recToks := append([]string{compactionDeliveryToken(state)}, midSessionCompactionSeenTokens(state.Data)...)
	if seenTx != nil {
		seenTx.RecordForProject(sessionID, state.Project, recToks...)
	} else {
		rememberInjectedIDsFor(dir, sessionID, state.Project, recToks)
	}
	if radarToks := extractRadarTokensFromText(packet); len(radarToks) > 0 {
		if radarKey := radarSeenLedgerKey(sessionID); radarKey != "" {
			if seenTx != nil {
				seenTx.RecordIDs(radarKey, radarToks...)
			} else {
				rememberInjectedIDs(dir, radarKey, radarToks...)
			}
		}
	}
	usage.RecordDigestPolicySessionsFrom(dir, usage.KindHook, packet, sessionID, 1, state.SourceSize,
		policy.Load().Describe(policy.ActivationAuto), []string{state.SessionID}, []string{state.Project})
	markSessionDisclaimerShownTx(seenTx, dir, sessionID, packet)
	return true, nil
}

// The metric counts raw transcript tool invocations, including tools whose
// hooks deja does not subscribe to. Missing or rewritten evidence is recorded
// as unmeasured; hook invocations are never substituted for action counts.
func measureCompactionRecovery(dir string, input toolHookInput) {
	if !sources.IsCompactionEditTool(input.ToolName) || input.SessionID == "" {
		return
	}
	state, found, err := index.Compaction(dir, input.SessionID, compactionWorkspace(hookProjectPath(input.CWD, input.WorkspaceRoots)))
	if err != nil || !found {
		return
	}
	pol := policy.Load()
	if !pol.Allows(policy.ActivationAuto, state.Project) || pol.Ignored(state.TranscriptPath, state.Workspace) {
		return
	}
	key := compactionUsageKey(state)
	if _, pending := usage.PendingCompaction(dir, key); !pending {
		return
	}
	result := usage.CompactionRecovery{Key: key}
	path := input.TranscriptPath
	if path == "" {
		path = state.TranscriptPath
	}
	current, err := sources.ReadCompactionTranscript(path, input.SessionID)
	if err == nil && current.Workspace == "" && state.Harness == "antigravity" {
		current.Workspace = state.Workspace
	}
	if err != nil {
		sourceTag := ""
		if strings.TrimSpace(path) != "" {
			sourceTag = state.Harness + ":" + shortHash(filepath.Clean(path))
		}
		result.Error, result.Failure = classifyCompactionError(err, "read_file", sourceTag)
	} else if current.Workspace == "" || compactionWorkspace(current.Workspace) != state.Workspace ||
		current.HeaderFingerprint != state.SourceHeaderFingerprint ||
		!sources.MatchesCompactionBoundary(current, state.SourceSize, state.SourceBoundaryFingerprint) {
		result.Error = "transcript_rewritten"
	} else if count, ok := sources.CountActionsBeforeEdit(current, state.SourceSize, state.LastToolCallID, input.ToolUseID); ok {
		result.ActionsBeforeEdit = count
	} else {
		result.Error = "boundary_unavailable"
	}
	usage.RecordCompactionRecovery(dir, result)
}
