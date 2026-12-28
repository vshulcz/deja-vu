package main

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
)

const (
	orientDefaultLimit = orientCommandsShown
	orientMaxLimit     = 100
)

type orientOptions struct {
	Project string
	Scope   string
	Limit   int
	JSON    bool
	Since   time.Duration
}

type orientEnvelopeJSON struct {
	orientEvidence
	SchemaVersion int             `json:"schema_version"`
	Project       string          `json:"project"`
	Count         int             `json:"count"`
	Text          string          `json:"text"`
	TeamCards     []index.TeamHit `json:"team_cards,omitempty"`
}

var orientFlags = []string{"--project", "--limit", "--json", "--scope", "--since"}

func parseOrient(args []string) (orientOptions, error) {
	o := orientOptions{Limit: orientDefaultLimit}
	args = splitKnownValueFlags(args, "--project", "--limit", "--scope", "--since")
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--json":
			o.JSON = true
		case "--project", "--limit", "--scope", "--since":
			if i+1 >= len(args) {
				return o, fmt.Errorf("%s needs value", a)
			}
			i++
			val := strings.TrimSpace(args[i])
			if val == "" {
				return o, fmt.Errorf("%s needs value", a)
			}
			switch a {
			case "--project":
				o.Project = val
			case "--scope":
				parsed, perr := parseReadScope(val)
				if perr != nil {
					return o, perr
				}
				o.Scope = parsed
			case "--since":
				d, err := parseDur(val)
				if err != nil {
					return o, err
				}
				o.Since = d
			case "--limit":
				n, perr := strconv.Atoi(val)
				if perr != nil || n < 1 || n > orientMaxLimit {
					return o, fmt.Errorf("--limit must be 1..%d", orientMaxLimit)
				}
				o.Limit = n
			}
		default:
			if strings.HasPrefix(a, "-") {
				return o, unknownFlag("orient", a, orientFlags)
			}
			return o, fmt.Errorf("orient takes no positional arguments — got %q; use --project to scope", a)
		}
	}
	return o, nil
}

func runOrient(dir string, args []string, w io.Writer) error {
	o, err := parseOrient(args)
	if err != nil {
		return err
	}
	readScope, rErr := parseReadScope(o.Scope)
	if rErr != nil {
		return rErr
	}
	cwd := howCwd()
	var teamHits []index.TeamHit
	if readScope != query.ScopePersonal {
		var tErr error
		teamHits, _, tErr = queryTeamForMode(dir, "", "", readScope, "orient", o.Project, cwd, nil, o.Limit)
		if tErr != nil {
			return tErr
		}
	}
	if readScope == query.ScopeTeam {
		where := firstNonEmpty(o.Project, filepath.Base(cwd), "this project")
		body := "deja: no verified team knowledge recorded here yet"
		if len(teamHits) > 0 {
			body = formatTeamHitsSection("Team knowledge:", teamHits)
		}
		if o.JSON {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			enc.SetEscapeHTML(false)
			return enc.Encode(orientEnvelopeJSON{
				SchemaVersion:  jsonout.Version,
				Project:        where,
				orientEvidence: emptyOrientEvidence(),
				Count:          len(teamHits),
				Text:           body,
				TeamCards:      teamHits,
			})
		}
		_, err = fmt.Fprintln(w, body)
		return err
	}
	if err = ensureForCLIRead(dir); err != nil {
		return ensureError(dir, err)
	}
	res, err := collectOrient(dir, cwd, o.Project, o.Limit, o.Since, policy.ActivationSearch, "", "")
	if err != nil {
		return err
	}
	body := res.Body
	count := res.Count
	if len(teamHits) > 0 {
		teamBlock := formatTeamHitsSection("Team knowledge:", teamHits)
		if body == "" {
			body = teamBlock
		} else {
			body += "\n\n" + teamBlock
		}
		count += len(teamHits)
	}
	if body == "" {
		switch {
		case res.Ignored > 0:
			body = strings.TrimSpace(ignoredHiddenNoteFor("answer", res.Ignored))
		case res.Hidden > 0:
			body = strings.TrimSpace(policyHiddenNote(policy.ActivationSearch, res.Hidden))
		case res.SessionCount > 0:
			body = fmt.Sprintf("deja: no recent commands or touched files recorded here yet (%s worked in %s — `deja recall` reads what they said)", pluralSessions(res.SessionCount), res.Where)
		case o.Since > 0:
			body = orientEmptyWindow(res.Where)
		default:
			body = "deja: no recent commands or touched files recorded here yet" + emptyStoreNote(dir)
		}
	}
	if o.JSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(orientEnvelopeJSON{
			SchemaVersion:  jsonout.Version,
			Project:        res.Where,
			orientEvidence: res.Evidence,
			Count:          count,
			Text:           body,
			TeamCards:      teamHits,
		})
	}
	if !o.JSON && res.Body != "" {
		resolvedScope, _ := resolveQueryScope(QueryScopeInput{
			CWD:        cwd,
			Project:    o.Project,
			Activation: policy.ActivationSearch,
		})
		if nudge := orientRulePromotionNudge(dir, cwd, resolvedScope.Projects); nudge != "" {
			body += "\n\nTip: " + nudge
		}
	}
	_, err = fmt.Fprintln(w, body)
	return err
}

func orientEmptyWindow(where string) string {
	return fmt.Sprintf("No matching sessions in %s during the requested time window.", where)
}
