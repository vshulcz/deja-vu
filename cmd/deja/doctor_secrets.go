package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/redact"
	"github.com/vshulcz/deja-vu/internal/sources"
)

const (
	auditReadBufBytes      = 512 * 1024
	auditMaxLineChunkBytes = 4 * 1024 * 1024
	auditMaxPEMBlockBytes  = 32 * 1024
)

// auditNamedSecretAllow mirrors index.SecretKindNamed so raw secret scanning
// restricts passes and reporting to concrete provider/protocol kinds.
var auditNamedSecretAllow = map[string]bool{
	"aws-access-key":     true,
	"aws-secret":         true,
	"aws-key":            true,
	"openai-key":         true,
	"anthropic-key":      true,
	"google-api-key":     true,
	"github-token":       true,
	"gitlab-token":       true,
	"groq-key":           true,
	"xai-key":            true,
	"npm-token":          true,
	"slack-token":        true,
	"huggingface-token":  true,
	"stripe-key":         true,
	"telegram-bot-token": true,
	"provider-token":     true,
	"private-key":        true,
	"jwt":                true,
	"bearer-token":       true,
	"cookie":             true,
	"url-credentials":    true,
	"webhook-url":        true,
	"command-password":   true,
	"password":           true,
}

type doctorSecretStoreRow struct {
	Name              string         `json:"name"`
	Files             int            `json:"files"`
	Bytes             int64          `json:"bytes"`
	SecretFiles       int            `json:"secret_files,omitempty"`
	SecretMatches     int            `json:"secret_matches,omitempty"`
	CredentialClasses map[string]int `json:"credential_classes,omitempty"`
}

type doctorSecretsReport struct {
	SchemaVersion     int                    `json:"schema_version"`
	Stores            []doctorSecretStoreRow `json:"stores"`
	TotalFiles        int                    `json:"total_files"`
	TotalBytes        int64                  `json:"total_bytes"`
	SecretsScanned    bool                   `json:"secrets_scanned"`
	SecretFiles       int                    `json:"secret_files"`
	SecretMatches     int                    `json:"secret_matches"`
	CredentialClasses map[string]int         `json:"credential_classes,omitempty"`
}

type auditStoreFile struct {
	path string
	size int64
}

type auditFileScanTask struct {
	storeName string
	path      string
	size      int64
}

type auditStoreSecretCounts struct {
	files   int
	matches int
	classes map[string]int
}

type secretStoreSpec struct {
	name  string
	files func() []string
}

func runDoctorSecrets(dir string, jsonOut, failOnSecrets bool, stdout io.Writer) error {
	_ = dir // Read-only raw transcript scan: never reads or creates an index.
	rep := collectDoctorSecretsReport()
	rep.SchemaVersion = jsonout.Version
	if jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return err
		}
		if failOnSecrets && rep.SecretMatches > 0 {
			return fmt.Errorf("%w: %d unredacted credential(s) found", errAlreadySaid, rep.SecretMatches)
		}
		return nil
	}
	printDoctorSecrets(stdout, rep)
	if failOnSecrets && rep.SecretMatches > 0 {
		return fmt.Errorf("%w: %d unredacted credential(s) found", errAlreadySaid, rep.SecretMatches)
	}
	return nil
}

func doctorSecretStoreSpecs() []secretStoreSpec {
	reg := sources.Registry()
	specs := make([]secretStoreSpec, 0, len(reg))
	for _, h := range reg {
		if h.Name == "deja" || h.Files == nil {
			continue
		}
		files := h.Files
		switch h.Name {
		case "cursor":
			files = cursorReadFiles
		case "grok":
			files = grokReadFiles
		}
		specs = append(specs, secretStoreSpec{name: h.Name, files: files})
	}
	return specs
}

func collectDoctorSecretsReport() doctorSecretsReport {
	var rep doctorSecretsReport
	rep.Stores = []doctorSecretStoreRow{}

	specs := doctorSecretStoreSpecs()
	skipStore := sources.ExcludedHarnesses()

	type storeScanResult struct {
		row   doctorSecretStoreRow
		ok    bool
		files []auditStoreFile
	}
	results := make([]storeScanResult, len(specs))
	jobs := make(chan int, len(specs))
	for i, sp := range specs {
		if sources.StoreSilenced(sp.name) || sources.HarnessExcludedIn(skipStore, sp.name) {
			continue
		}
		jobs <- i
	}
	close(jobs)
	nJobs := len(jobs)

	var wg sync.WaitGroup
	workers := min(nJobs, max(runtime.GOMAXPROCS(0), 4))
	for range workers {
		wg.Go(func() {
			for i := range jobs {
				sp := specs[i]
				files, infos, sz := statPresentFiles(sp.files()...)
				if len(files) == 0 {
					continue
				}
				if sp.name == "opencode" {
					if ok, err := sources.OpencodeHasSessions(); err == nil && !ok {
						continue
					}
				}
				afs := make([]auditStoreFile, len(files))
				for j, p := range files {
					var fsz int64
					if j < len(infos) && infos[j] != nil {
						fsz = infos[j].Size()
					}
					afs[j] = auditStoreFile{path: p, size: fsz}
				}
				results[i] = storeScanResult{
					row: doctorSecretStoreRow{
						Name:  sp.name,
						Files: len(files),
						Bytes: sz,
					},
					ok:    true,
					files: afs,
				}
			}
		})
	}
	wg.Wait()

	storeFiles := make(map[string][]auditStoreFile, len(results))
	for i, res := range results {
		if !res.ok {
			continue
		}
		rep.Stores = append(rep.Stores, res.row)
		rep.TotalFiles += res.row.Files
		rep.TotalBytes += res.row.Bytes
		storeFiles[specs[i].name] = res.files
	}
	sort.Slice(rep.Stores, func(i, j int) bool {
		if rep.Stores[i].Bytes != rep.Stores[j].Bytes {
			return rep.Stores[i].Bytes > rep.Stores[j].Bytes
		}
		return rep.Stores[i].Name < rep.Stores[j].Name
	})

	applyDoctorSecretScan(&rep, storeFiles)
	return rep
}

func statPresentFiles(paths ...string) (present []string, infos []os.FileInfo, totalBytes int64) {
	seen := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		if p == "" {
			continue
		}
		fi, err := os.Stat(p)
		if err != nil || fi.IsDir() {
			continue
		}
		present = append(present, p)
		infos = append(infos, fi)
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			totalBytes += fi.Size()
		}
	}
	return present, infos, totalBytes
}

func printDoctorSecrets(w io.Writer, rep doctorSecretsReport) {
	if len(rep.Stores) == 0 {
		fmt.Fprintln(w, "stores:   none detected on this machine")
	} else {
		names := make([]string, 0, min(len(rep.Stores), 6))
		for i, s := range rep.Stores {
			if i >= 6 {
				break
			}
			names = append(names, fmt.Sprintf("%s (%d)", s.Name, s.Files))
		}
		extra := ""
		if len(rep.Stores) > 6 {
			extra = fmt.Sprintf(" +%d more", len(rep.Stores)-6)
		}
		fmt.Fprintf(w, "stores:   %d agent store%s, %s transcript file%s (%s) — %s%s\n",
			len(rep.Stores), pluralS(len(rep.Stores)),
			grouped(rep.TotalFiles), pluralS(rep.TotalFiles),
			humanBytes(rep.TotalBytes),
			strings.Join(names, ", "), extra)
	}

	if rep.SecretMatches == 0 {
		fmt.Fprintln(w, "secrets:  0 unredacted credentials found in raw transcripts")
		return
	}
	matchWord := "match"
	if rep.SecretMatches != 1 {
		matchWord = "matches"
	}
	var storeParts []string
	for _, s := range rep.Stores {
		if s.SecretMatches > 0 {
			storeParts = append(storeParts, fmt.Sprintf("%s (%d file%s)", s.Name, s.SecretFiles, pluralS(s.SecretFiles)))
		}
	}
	fmt.Fprintf(w, "secrets:  %s unredacted %s across %s file%s (%s) — %s\n",
		grouped(rep.SecretMatches), matchWord,
		grouped(rep.SecretFiles), pluralS(rep.SecretFiles),
		strings.Join(storeParts, ", "),
		formatAuditClassSummary(rep.CredentialClasses))
}

func auditShouldSkipPath(p string) bool {
	if sources.IsClaudeMemDB(p) {
		return true
	}
	lower := strings.ToLower(p)
	for _, suf := range []string{".db-wal", ".db-shm", ".sqlite-wal", ".sqlite-shm"} {
		if strings.HasSuffix(lower, suf) {
			return true
		}
	}
	switch strings.ToLower(filepath.Ext(p)) {
	case ".db", ".sqlite", ".sqlite3", ".vscdb", ".zst", ".zstd", ".gz", ".zip",
		".png", ".jpg", ".jpeg", ".webp", ".pdf", ".wasm", ".bin":
		return true
	default:
		return false
	}
}

func auditScanFileWithReader(path string, br *bufio.Reader, lineBuf *[]byte) map[string]int {
	if auditShouldSkipPath(path) {
		return nil
	}
	f, openErr := os.Open(path)
	if openErr != nil {
		return nil
	}
	defer f.Close()

	br.Reset(f)
	peek, peekErr := br.Peek(4096)
	if peekErr != nil && !errors.Is(peekErr, io.EOF) {
		return nil
	}
	if len(peek) == 0 || bytes.IndexByte(peek, 0) >= 0 {
		return nil
	}

	counts := map[string]int{}
	inPEM := false
	var pemBuf strings.Builder
	prevKeyLine := ""

	record := func(text string) map[string]int {
		raw := redact.ScanKinds(text, auditNamedSecretAllow)
		if len(raw) == 0 {
			return nil
		}
		out := map[string]int{}
		for kind, c := range raw {
			if c > 0 && index.SecretKindNamed(kind) {
				out[kind] += c
				counts[kind] += c
			}
		}
		return out
	}

	streamErr := auditStreamChunksReader(br, lineBuf, func(line string) {
		trimmed := strings.TrimSpace(line)
		if !inPEM && strings.Contains(line, "-----BEGIN ") &&
			strings.Contains(line, "PRIVATE KEY-----") &&
			!strings.Contains(line, "-----END ") {
			inPEM = true
			pemBuf.Reset()
			pemBuf.WriteString(line)
			pemBuf.WriteByte('\n')
			prevKeyLine = ""
			return
		}
		if inPEM {
			if pemBuf.Len()+len(line)+1 <= auditMaxPEMBlockBytes {
				pemBuf.WriteString(line)
				pemBuf.WriteByte('\n')
			}
			if strings.Contains(line, "-----END ") || pemBuf.Len() >= auditMaxPEMBlockBytes {
				record(pemBuf.String())
				pemBuf.Reset()
				inPEM = false
			}
			prevKeyLine = ""
			return
		}

		c1 := record(line)
		if prevKeyLine != "" && trimmed != "" {
			rawJoined := redact.ScanKinds(prevKeyLine+" "+trimmed, auditNamedSecretAllow)
			for kind, c2 := range rawJoined {
				if index.SecretKindNamed(kind) && c2 > c1[kind] {
					counts[kind] += c2 - c1[kind]
				}
			}
		}
		if len(c1) == 0 && strings.HasSuffix(trimmed, ":") && len(trimmed) <= 256 {
			prevKeyLine = trimmed
		} else {
			prevKeyLine = ""
		}
	})
	if streamErr != nil {
		return nil
	}
	if inPEM && pemBuf.Len() > 0 {
		record(pemBuf.String())
	}
	return counts
}

func auditStreamChunks(r io.Reader, fn func(line string)) error {
	br := bufio.NewReaderSize(r, auditReadBufBytes)
	var lineBuf []byte
	return auditStreamChunksReader(br, &lineBuf, fn)
}

func auditStreamChunksReader(br *bufio.Reader, lineBuf *[]byte, fn func(line string)) error {
	buf := (*lineBuf)[:0]
	defer func() {
		if cap(buf) > auditReadBufBytes {
			*lineBuf = nil
		} else {
			*lineBuf = buf[:0]
		}
	}()
	for {
		frag, err := br.ReadSlice('\n')
		if !errors.Is(err, bufio.ErrBufferFull) {
			if len(buf) == 0 {
				trimmed := bytes.TrimRight(frag, "\r\n")
				if len(trimmed) > 0 {
					fn(string(trimmed))
				}
			} else {
				buf = append(buf, frag...)
				if len(buf) > 0 {
					line := strings.TrimRight(string(buf), "\r\n")
					if line != "" {
						fn(line)
					}
					buf = buf[:0]
				}
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			continue
		}
		buf = append(buf, frag...)
		if len(buf) >= auditMaxLineChunkBytes {
			cut := auditChunkSplitIndex(buf)
			fn(string(buf[:cut]))
			tail := len(buf) - cut
			copy(buf, buf[cut:])
			buf = buf[:tail]
		}
	}
}

func auditChunkSplitIndex(buf []byte) int {
	lo := max(len(buf)-16*1024, 1)
	for i := len(buf) - 1; i >= lo; i-- {
		switch buf[i] {
		case '\n', ',', ';', '}', ']', ' ', '\t':
			return i + 1
		}
	}
	return len(buf)
}

func buildDoctorSecretTasks(stores []doctorSecretStoreRow, storeFiles map[string][]auditStoreFile) []auditFileScanTask {
	var tasks []auditFileScanTask
	for _, row := range stores {
		for _, f := range storeFiles[row.Name] {
			tasks = append(tasks, auditFileScanTask{
				storeName: row.Name,
				path:      f.path,
				size:      f.size,
			})
		}
	}
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i].size != tasks[j].size {
			return tasks[i].size > tasks[j].size
		}
		if tasks[i].storeName != tasks[j].storeName {
			return tasks[i].storeName < tasks[j].storeName
		}
		return tasks[i].path < tasks[j].path
	})
	return tasks
}

func applyDoctorSecretScan(rep *doctorSecretsReport, storeFiles map[string][]auditStoreFile) {
	rep.SecretsScanned = true
	tasks := buildDoctorSecretTasks(rep.Stores, storeFiles)
	if len(tasks) == 0 {
		return
	}

	type scannedItem struct {
		storeName string
		path      string
		counts    map[string]int
	}
	jobs := make(chan auditFileScanTask, len(tasks))
	for _, t := range tasks {
		jobs <- t
	}
	close(jobs)

	var (
		mu      sync.Mutex
		scanned = make([]scannedItem, 0, len(tasks))
		wg      sync.WaitGroup
	)
	workers := min(len(tasks), max(runtime.GOMAXPROCS(0), 4))
	for range workers {
		wg.Go(func() {
			br := bufio.NewReaderSize(nil, auditReadBufBytes)
			var lineBuf []byte
			for task := range jobs {
				counts := auditScanFileWithReader(task.path, br, &lineBuf)
				if len(counts) == 0 {
					continue
				}
				mu.Lock()
				scanned = append(scanned, scannedItem{
					storeName: task.storeName,
					path:      task.path,
					counts:    counts,
				})
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	byStore := map[string]*auditStoreSecretCounts{}
	seenPaths := map[string]bool{}
	totalClasses := map[string]int{}

	for _, item := range scanned {
		sc := byStore[item.storeName]
		if sc == nil {
			sc = &auditStoreSecretCounts{classes: map[string]int{}}
			byStore[item.storeName] = sc
		}
		sc.files++
		fileMatches := 0
		for kind, n := range item.counts {
			sc.classes[kind] += n
			fileMatches += n
		}
		sc.matches += fileMatches

		if !seenPaths[item.path] {
			seenPaths[item.path] = true
			rep.SecretFiles++
			rep.SecretMatches += fileMatches
			for kind, n := range item.counts {
				totalClasses[kind] += n
			}
		}
	}

	for i := range rep.Stores {
		sc := byStore[rep.Stores[i].Name]
		if sc == nil || sc.matches == 0 {
			continue
		}
		rep.Stores[i].SecretFiles = sc.files
		rep.Stores[i].SecretMatches = sc.matches
		rep.Stores[i].CredentialClasses = maps.Clone(sc.classes)
	}
	if len(totalClasses) > 0 {
		rep.CredentialClasses = totalClasses
	}
}

func formatAuditClassSummary(classes map[string]int) string {
	type classCount struct {
		name  string
		count int
	}
	items := make([]classCount, 0, len(classes))
	for k, v := range classes {
		if v > 0 {
			items = append(items, classCount{name: k, count: v})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].count != items[j].count {
			return items[i].count > items[j].count
		}
		return items[i].name < items[j].name
	})
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, it.name+" ("+grouped(it.count)+")")
	}
	return strings.Join(parts, ", ")
}
