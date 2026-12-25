// Package peers remembers the machines this one exchanges memory with.
//
// A sync had to be told its host every time, so with three machines it was six
// commands and a thing to remember rather than a thing that happens. Worse,
// nothing recorded that an exchange had happened at all: a laptop whose ssh key
// stopped working kept answering from a history that quietly stopped growing,
// and there was no screen anywhere that would have said so.
package peers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

// Peer is one machine and when memory last moved each way. Push and pull are
// kept apart because they fail apart: a host that accepts what this machine
// sends but has stopped sending back is a broken sync that looks fine.
type Peer struct {
	Host     string    `json:"host"`
	LastPush time.Time `json:"last_push"`
	LastPull time.Time `json:"last_pull"`
	// LastError is why the most recent exchange failed, empty once one
	// succeeds. A peer that has been failing for a week is the thing this file
	// exists to make visible.
	LastError string `json:"last_error,omitempty"`
	// Machine is what the host calls itself, learned from the records that
	// arrived from it. Host is an ssh alias someone typed, and an imported
	// session is stamped with the sender's own hostname, so counting what came
	// from a machine by its alias found nothing whenever the two differ — the
	// normal case for anyone with an ssh config (#1887). Absent until a pull
	// has something to learn from, so a file written before this reads
	// unchanged.
	Machine string `json:"machine,omitempty"`
}

// Last is the more recent of the two directions.
func (p Peer) Last() time.Time {
	if p.LastPull.After(p.LastPush) {
		return p.LastPull
	}
	return p.LastPush
}

type file struct {
	Peers []Peer `json:"peers"`
}

// Path is where the list lives. Beside policy.json rather than inside the
// index: which machines you sync with outlives any one index, and a rebuild
// must not lose them.
func Path() string {
	if p := os.Getenv("DEJA_PEERS_FILE"); p != "" {
		return p
	}
	// A relative XDG_CONFIG_HOME is ignored rather than followed, as the spec
	// says; ConfigHome is the one place that decides it.
	base := sources.ConfigHome()
	// And nowhere, rather than somewhere relative: Home() answers "" when there
	// is no home directory, so this was `.config/deja/peers.json` — and this
	// file is one deja writes, so `deja peer add` left a list in whatever
	// checkout it ran in, where nothing would read it again (#2790, the shape
	// #2785 fixed for the policy file).
	if !filepath.IsAbs(base) {
		return ""
	}
	return filepath.Join(base, "deja", "peers.json")
}

// Load reads the list. Any read or parse failure means no peers — a sync must
// not break because a config file is malformed, and doctor is where that gets
// reported.
func Load() []Peer {
	list, _ := Snapshot()
	return list
}

// Snapshot is Load and Problem from one read of the file, for a caller that
// reports both. Asking twice re-read a file that a sync may be rewriting
// between the two calls, so the list and the reason could describe different
// states of it.
func Snapshot() ([]Peer, string) {
	var f file
	b, err := os.ReadFile(Path())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// Never synced is not a fault.
			return nil, ""
		}
		return nil, err.Error()
	}
	// Notepad and PowerShell 5 save UTF-8 with a BOM, which encoding/json
	// refuses.
	b, _ = ingestio.StripUTF8BOM(b)
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err.Error()
	}
	out := f.Peers[:0:0]
	seen := map[string]int{}
	var refused []string
	for _, p := range f.Peers {
		if p.Host = strings.TrimSpace(p.Host); p.Host == "" {
			continue
		}
		// The file is hand-editable, and a host in it reaches ssh the same way
		// one typed on the command line does.
		if !ValidHost(p.Host) {
			refused = append(refused, fmt.Sprintf("%q", p.Host))
			continue
		}
		// One machine named twice was two rows, and Record only ever updated
		// the first: the other showed a months-old failure beside the same
		// machine reporting a sync this morning, and a bare `deja sync` opened
		// two connections to it (#1853). A file can hold the same host twice
		// through a hand-edit or a restored backup, and — until #1867 — through
		// deja's own writes, when the two syncs spelled the host differently.
		// The row keeps the spelling it was written with: that is what the
		// report prints and what sessions_from_there is counted against.
		if at, ok := seen[identity(p.Host)]; ok {
			out[at] = mergePeers(out[at], p)
			continue
		}
		seen[identity(p.Host)] = len(out)
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	if len(out) == 0 && len(refused) > 0 {
		// A list holding only such rows would otherwise read as a machine that
		// never synced. With a good row beside them there is no reason to give:
		// a caller that gets one reports the whole file as unreadable.
		return nil, trimError("no valid host in it, only " + strings.Join(refused, ", "))
	}
	return out, ""
}

// identity is what makes two names one machine. ssh lowercases a host before
// it matches it and a DNS name is case-insensitive (RFC 4343), so `Laptop` and
// `laptop` are one machine — comparing byte for byte gave it two rows, two
// connections from a bare `deja sync`, and a watermark each, so the second
// pushed everything the first had already delivered (#1867).
//
// Only the part after the last @: the half before it is an account name, and
// `Root@box` and `root@box` are two logins.
func identity(host string) string {
	at := strings.LastIndex(host, "@")
	return host[:at+1] + strings.ToLower(host[at+1:])
}

// Identity is that rule for a caller outside this package: anything keyed by a
// machine name has to agree with the list about which names are one machine.
// `deja doctor` counts imported sessions by the name the sending machine calls
// itself, which is a hostname — capitalised on macOS — against an ssh alias
// that usually is not (#1876).
func Identity(host string) string {
	return identity(strings.TrimSpace(host))
}

// Canonical is how a host named on the command line should be spelled for the
// rest of a run: the spelling deja already stored for that machine, if it knows
// it. Watermarks are namespaced by the peer string, so `deja sync ssh laptop`
// against a row written `Laptop` had a watermark of its own and pushed
// everything the machine already had (#1867).
func Canonical(host string) string {
	host = strings.TrimSpace(host)
	for _, p := range Load() {
		if identity(p.Host) == identity(host) {
			return p.Host
		}
	}
	return host
}

// mergePeers folds two rows for one machine. Each direction keeps its newest
// timestamp, and the error belongs to whichever exchange happened last: an old
// failure is not news about a machine that has synced since.
func mergePeers(a, b Peer) Peer {
	out := a
	if b.LastPush.After(out.LastPush) {
		out.LastPush = b.LastPush
	}
	if b.LastPull.After(out.LastPull) {
		out.LastPull = b.LastPull
	}
	if b.Last().After(a.Last()) {
		out.LastError = b.LastError
	}
	if out.Machine == "" {
		out.Machine = b.Machine
	}
	return out
}

// ValidHost reports whether host is safe to store and pass to ssh/scp as a
// positional host operand: non-empty, free of whitespace and control
// characters, and with neither half empty or flag-shaped when it is written
// user@host.
func ValidHost(host string) bool {
	if host == "" || host[0] == '-' || host[0] == '@' {
		return false
	}
	// After the last @, as in identity: a login may hold one of its own.
	if machine := host[strings.LastIndex(host, "@")+1:]; machine == "" || machine[0] == '-' {
		return false
	}
	return !strings.ContainsFunc(host, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

// Record notes an exchange with a host: which way it went, and whether it
// worked. A host is added the first time it is named, so `deja sync ssh devbox`
// once is all it takes for `deja sync` to know about devbox afterwards.
func Record(host string, pulled bool, when time.Time, err error) error {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil
	}
	if !ValidHost(host) {
		return fmt.Errorf("invalid peer host %q", host)
	}
	// Locked around the read, the edit and the write: without it two syncs
	// finishing at once each wrote back the list they had read, and the second
	// one dropped the first one's machine (#1883).
	return withLock(func() error {
		return recordLocked(host, pulled, when, err)
	})
}

func recordLocked(host string, pulled bool, when time.Time, err error) error {
	list := Load()
	i := -1
	for k := range list {
		if identity(list[k].Host) == identity(host) {
			i = k
			break
		}
	}
	if i < 0 {
		list = append(list, Peer{Host: host})
		i = len(list) - 1
	}
	switch {
	case err != nil:
		// The failure is recorded, the timestamp is not: "last exchanged
		// tuesday" has to mean memory actually moved.
		list[i].LastError = trimError(err.Error())
	case when.IsZero():
		// A caller with nothing to report — a push that found nothing to send,
		// so no connection was opened. The host is remembered; what it did
		// last time is not overwritten with a zero (#1780).
	default:
		list[i].LastError = ""
		if pulled {
			list[i].LastPull = when.UTC()
		} else {
			list[i].LastPush = when.UTC()
		}
	}
	return save(list)
}

// machineNameMax bounds a learned name. A hostname's own limit is 253 bytes;
// this is the same figure deja bounds an exported field to.
const machineNameMax = 120

// Learn notes what a host calls itself, so what arrived from it can be counted
// against its row. Nothing is written when the name is empty or already there.
func Learn(host, machine string) error {
	// Control characters go first: the name is printed in reports, where an
	// escape sequence from another machine would reach this terminal.
	machine = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, machine)
	host, machine = strings.TrimSpace(host), strings.TrimSpace(machine)
	if host == "" || machine == "" {
		return nil
	}
	// The name is another machine's word for itself. Import already bounds it,
	// but this file outlives any one index and is read by every sync, so the
	// bound is applied where the value is written rather than trusted from
	// upstream. A name longer than this is not one.
	if r := []rune(machine); len(r) > machineNameMax {
		machine = string(r[:machineNameMax])
	}
	return withLock(func() error {
		list := Load()
		for i := range list {
			if identity(list[i].Host) != identity(host) {
				continue
			}
			if list[i].Machine == machine {
				return nil
			}
			list[i].Machine = machine
			return save(list)
		}
		return nil
	})
}

// Forget drops a host from the list. Reports whether it was there.
func Forget(host string) (bool, error) {
	host = strings.TrimSpace(host)
	var found bool
	err := withLock(func() error {
		var ferr error
		found, ferr = forgetLocked(host)
		return ferr
	})
	return found, err
}

// forgetLocked is Forget with the list already held.
func forgetLocked(host string) (bool, error) {
	list := Load()
	out := list[:0:0]
	found := false
	for _, p := range list {
		// Either name reaches the row. The ssh host is what the peer was added
		// under; the machine name is what it calls itself, and it is the word
		// every surface prints for work that came from there — `deja last`,
		// recall lines, the doctor imported rows — so it is the word a reader
		// is likeliest to have in hand (#2405).
		if identity(p.Host) == identity(host) ||
			(p.Machine != "" && identity(p.Machine) == identity(host)) {
			found = true
			continue
		}
		out = append(out, p)
	}
	if !found {
		return false, nil
	}
	return true, save(out)
}

// errNoHome is what every writer answers when there is nowhere to keep the
// list. It names the way out, as deja's own homeless refusal does.
var errNoHome = errors.New("no home directory, so there is nowhere to keep the peer list — set HOME or XDG_CONFIG_HOME to an absolute path")

func save(list []Peer) error {
	sort.Slice(list, func(i, j int) bool { return list[i].Host < list[j].Host })
	b, err := json.MarshalIndent(file{Peers: list}, "", "  ")
	if err != nil {
		return err
	}
	path := Path()
	if path == "" {
		return errNoHome
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// Written whole through a temp file: a sync interrupted midway must not
	// leave a half-written list that Load then silently reads as no peers.
	// atomicfile rather than a temp of our own, because ours was named for the
	// file rather than for the writer — two syncs wrote into the one temp and
	// renamed it in turn, so one of them could publish a list holding half of
	// each, or fail outright on a temp the other had already renamed (#1883).
	return atomicfile.Write(path, append(b, '\n'), 0o600)
}

// trimError keeps a failure short enough to sit on one line of a report. The
// whole of an ssh failure is several lines of remote banner.
func trimError(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const most = 160
	if r := []rune(s); len(r) > most {
		return strings.TrimSpace(string(r[:most])) + "…"
	}
	return s
}
