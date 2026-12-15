package sources

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// pgColumns answers deja's column lookups for a store whose messages.timestamp
// has the given type, and records the other statements.
func pgColumns(t *testing.T, dataType, fingerprint string) *[]string {
	t.Helper()
	var sent []string
	t.Cleanup(SetHermesPGRunner(func(_, q string) ([]byte, error) {
		switch {
		case strings.Contains(q, "information_schema") && strings.Contains(q, "'messages'"):
			return []byte(dataType + "\n"), nil
		case strings.HasPrefix(q, "select count(*)"):
			sent = append(sent, q)
			return []byte(fingerprint), nil
		}
		sent = append(sent, q)
		return []byte("[]"), nil
	}))
	return &sent
}

// A timestamptz cannot be compared with a number, and psql prints one in a form
// deja does not read, so both queries take its epoch. The watermark keeps its
// fraction and steps back a second: a column of whole seconds gives a follow-up
// in the watermark's own second the same value.
func TestHermesPGReadsNumericAndTimestampColumns(t *testing.T) {
	since := time.Unix(1785000000, 250_000_000)
	for _, c := range []struct{ dataType, column string }{
		{"double precision", "timestamp"},
		{"bigint", "timestamp"},
		{"", "timestamp"}, // the lookup found nothing
		{"timestamp with time zone", "extract(epoch from timestamp)"},
		{"timestamp without time zone", "extract(epoch from timestamp)"},
	} {
		t.Run(c.dataType, func(t *testing.T) {
			sent := pgColumns(t, c.dataType, "3|1785000000.250000")
			_, newest, err := HermesPGFingerprint("postgres://x")
			if err != nil || newest != since.UnixNano() {
				t.Fatalf("fingerprint = %d, %v, want %d", newest, err, since.UnixNano())
			}
			if want := "max(" + c.column + ")::text"; !strings.Contains((*sent)[0], want) {
				t.Errorf("fingerprint query %q has no %q", (*sent)[0], want)
			}
			if _, err := ParseHermesPG("postgres://x", newest); err != nil {
				t.Fatal(err)
			}
			if want := "where " + c.column + " > 1785000000.250000 - 1)"; !strings.Contains((*sent)[1], want) {
				t.Errorf("incremental query %q has no %q", (*sent)[1], want)
			}
		})
	}
}

// Another schema's sessions table can have columns this one lacks; naming one
// of them failed the read and lost every session's cwd.
func TestHermesPGSessionMetaReadsTheSearchPathOnly(t *testing.T) {
	defer SetHermesPGRunner(func(_, q string) ([]byte, error) {
		switch {
		case strings.Contains(q, "information_schema"):
			if strings.Contains(q, "to_regclass('sessions')") {
				return []byte(`["id","cwd"]`), nil
			}
			return []byte(`["id","cwd","source"]`), nil
		case strings.Contains(q, "source::text"):
			return nil, errors.New(`psql: column "source" does not exist`)
		}
		return []byte(`[{"id":"s-1","cwd":"/w/app"}]`), nil
	})()
	if got := hermesPGSessionMeta("postgres://x")["s-1"].Cwd; got != "/w/app" {
		t.Errorf("cwd = %q, want /w/app", got)
	}
}
