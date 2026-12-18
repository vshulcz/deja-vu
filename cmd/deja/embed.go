package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/vshulcz/deja-vu/internal/embed"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
)

// embedFlags is empty: embed takes no flags.
var embedFlags = []string{}

func runEmbed(dir string, args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runEmbedContext(ctx, dir, args, os.Stderr)
}

func runEmbedContext(ctx context.Context, dir string, args []string, errOut io.Writer) error {
	if errOut == nil {
		errOut = io.Discard
	}
	if len(args) != 0 {
		// embed takes no flags and no positional words; a dash token gets the
		// flag refusal, a bare word is refused as what it is (#6425).
		if !strings.HasPrefix(args[0], "-") {
			return fmt.Errorf("embed: unexpected argument %q — it takes no flags and no arguments", args[0])
		}
		return unknownFlag("embed", args[0], embedFlags)
	}
	if err := index.Ensure(dir, "", false, errOut); err != nil { //nolint:contextcheck // index.Ensure takes no ctx; ctx cancels embed batching afterward
		return err
	}
	client, err := embed.NewContext(ctx)
	if err != nil {
		return err
	}
	keep, held, err := embedPolicyKeep(dir)
	if err != nil {
		return err
	}
	_, err = embed.IndexContext(ctx, dir, client, keep)
	// Said out loud, because the alternative is a sidecar that quietly covers
	// less than the index and semantic search that quietly answers from less.
	if n := held(); n > 0 {
		fmt.Fprintf(errOut, "deja: %d record%s stayed here — the trust policy withholds them on at least one path, and embedding sends text off the machine (`deja doctor`)\n", n, pluralS(n))
	}
	if errors.Is(err, context.Canceled) && client.AsyncBatch() {
		fmt.Fprintln(errOut, "deja: interrupted — async embed batch stays queued; run `deja embed` again to resume")
	}
	return err
}

// embedPolicyKeep skips records the trust policy withholds on any activation.
// Embedding is the one operation that puts session text in front of a third
// party, and no activation describes it, so it takes the agreement of all three
// rather than borrowing `search` — which is usually the loosest of them, and
// under which a machine shipped text it refused to show its own agent (#1311).
// A record whose session is not in the visible manifest fails closed:
// tombstoned or unknown origins never leave the machine.
func embedPolicyKeep(dir string) (func(index.Record) bool, func() int, error) {
	held := 0
	metas, err := index.AllMeta(dir)
	if err != nil {
		// A nil filter means "embed everything", so an unreadable manifest used
		// to open the gate wide at the one moment nothing could be checked. An
		// egress gate fails closed: no origins known, nothing leaves.
		return nil, nil, fmt.Errorf("embed: cannot read which sessions are local before sending text off the machine: %w", err)
	}
	byKey := make(map[string]index.SessionMeta, len(metas))
	for _, m := range metas {
		byKey[m.Key()] = m
	}
	pol := policy.Load()
	return func(r index.Record) bool {
			m, ok := byKey[r.Key]
			if !ok {
				held++
				return false
			}
			if metaVisible(pol, "", m) && pol.AllowsEgress(m.Project) {
				return true
			}
			held++
			return false
		}, func() int {
			return held
		}, nil
}

// saidSidecarUnreadable keeps the note below to once per broken file: an empty
// search runs the rerank and then the semantic tier, and one broken file is one
// fact. Cleared when a read succeeds, so the MCP server — which lives for the
// whole session — reports a file that breaks, is rebuilt and breaks again.
var saidSidecarUnreadable atomic.Bool

// unreadableSidecarNote names a sidecar that is on disk and will not parse.
// Falling back to the lexical order is right — a recall must not fail over its
// own bookkeeping — but this was the one cause of "semantic results stopped"
// that said nothing, while an unreachable endpoint on the same path has always
// printed a line (#2201). A sidecar that is simply not there is the ordinary
// case and stays quiet.
func unreadableSidecarNote(dir string, err error) string {
	if saidSidecarUnreadable.Load() {
		return ""
	}
	if _, statErr := os.Stat(embed.Path(dir)); statErr != nil {
		return ""
	}
	if !saidSidecarUnreadable.CompareAndSwap(false, true) {
		return ""
	}
	return fmt.Sprintf("deja: the vector sidecar will not parse (%v) — semantic search is off until `deja embed` writes it again\n", err)
}

// saidSidecarStale keeps the note below to once per retired file, on the same
// terms as saidSidecarUnreadable, and is cleared when a usable sidecar turns up.
var saidSidecarStale atomic.Bool

// staleSidecarNote names a sidecar built for an earlier index. Vectors address
// records by offset, so a rebuild of records.bin retires them and search refuses
// the file (#1355) — which one more indexed session is enough to cause, so this
// is the state a machine that embeds passes through routinely, and it used to
// pass through it in silence (#2208).
func staleSidecarNote() string {
	if !saidSidecarStale.CompareAndSwap(false, true) {
		return ""
	}
	return "deja: the vector sidecar was built for an earlier index — semantic search is off until `deja embed` runs again\n"
}

// rerankPool is the candidate window maybeRerank reorders before the page cap
// trims the result (#4976).
const rerankPool = 64

func embedOff() bool { return embed.Disabled() }

func rerankCandidateLimit(dir string, o search.Options) int {
	if o.All || o.Regex || o.NoEmbed || embedOff() || o.Sort == search.SortDate {
		return 0
	}
	if _, err := os.Stat(embed.Path(dir)); err != nil {
		return 0
	}
	want := o.Limit
	if want <= 0 {
		want = search.DefaultLimit
	}
	return max(want, rerankPool)
}

func maybeRerank(dir string, hits []search.Hit, o search.Options, notice *os.File) []search.Hit {
	if o.Regex || o.NoEmbed || embedOff() {
		return hits
	}
	sidecar, err := embed.Read(dir)
	if err != nil {
		fmt.Fprint(notice, unreadableSidecarNote(dir, err))
		return hits
	}
	saidSidecarUnreadable.Store(false)
	if embed.Stale(dir, sidecar) {
		fmt.Fprint(notice, staleSidecarNote())
		return hits
	}
	saidSidecarStale.Store(false)
	client, err := embed.New()
	if err != nil {
		fmt.Fprintln(notice, "deja: semantic rerank unavailable; using lexical order")
		return hits
	}
	if !client.Made(sidecar) {
		fmt.Fprint(notice, client.MadeNote(sidecar))
		return hits
	}
	// The client waits up to two minutes for a batch while indexing; a query
	// keeps the half minute it always had.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, fused, err := embed.RerankAndFuse(ctx, dir, hits, o, sidecar, client)
	if err != nil {
		fmt.Fprintln(notice, "deja: semantic rerank failed; using lexical order")
		return hits
	}
	if fused {
		act := o.Activation
		if act == "" {
			act = policy.ActivationSearch
		}
		out, _ = policyFilterHitsCounted(act, out)
	}
	// The rerank is a new order over the same hits, and it does not know that
	// a promoted note and the transcript it was distilled from are not rivals:
	// it put the transcript back above its own note, which is the ordering
	// `promote` tells the reader it has just arranged (#2083).
	search.LiftNotesAboveTheirSource(out)
	return out
}

func maybeSemantic(dir string, hits []search.Hit, o search.Options, notice *os.File) ([]search.Hit, bool) {
	if len(hits) != 0 || o.Regex || o.NoEmbed || embedOff() {
		return hits, false
	}
	sidecar, err := embed.Read(dir)
	if err != nil {
		fmt.Fprint(notice, unreadableSidecarNote(dir, err))
		return hits, false
	}
	saidSidecarUnreadable.Store(false)
	if embed.Stale(dir, sidecar) {
		fmt.Fprint(notice, staleSidecarNote())
		return hits, false
	}
	saidSidecarStale.Store(false)
	client, err := embed.New()
	if err != nil {
		return hits, false
	}
	if !client.Made(sidecar) {
		fmt.Fprint(notice, client.MadeNote(sidecar))
		return hits, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := embed.SemanticSearch(ctx, dir, o, sidecar, client)
	if err != nil || len(out) == 0 {
		return hits, false
	}
	// A ranking of its own, so the same rule applies: a note and the
	// transcript it was distilled from are not rivals (#2083).
	search.LiftNotesAboveTheirSource(out)
	fmt.Fprintln(notice, "deja: no lexical match, semantic results:")
	return out, true
}
