//go:build linux || darwin

package embed

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func TestSearchReadRejectsVaultTransition(t *testing.T) {
	for _, overlap := range []bool{false, true} {
		name := "normal-init-lock"
		if overlap {
			name = "lock-before-sidecar-migration"
		}
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			dir := filepath.Join(base, "index.db")
			t.Setenv("HOME", base)
			t.Setenv("XDG_CONFIG_HOME", base)
			t.Setenv("XDG_CACHE_HOME", base)
			t.Setenv("DEJA_NOTES_FILE", filepath.Join(base, "notes.jsonl"))
			t.Setenv("DEJA_VAULT_FILE", filepath.Join(base, "vault.json"))
			t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
			t.Setenv("DEJA_VAULT_PASSPHRASE", "test-passphrase-123")
			t.Setenv("DEJA_SHARED_GROUP", "")
			vault.ClearCache()
			ReleaseMemo()
			t.Cleanup(vault.ClearCache)
			t.Cleanup(ReleaseMemo)
			oldKDF := vault.KDFIterations
			vault.KDFIterations = 1000
			t.Cleanup(func() { vault.KDFIterations = oldKDF })
			original := Sidecar{Model: "probe", Generation: "g", Dim: 2, Covered: 2, Vectors: []Vector{
				{Offset: 1, Ident: 1, Key: "claude:a", Values: []float32{0, 1}},
				{Offset: 2, Ident: 2, Key: "claude:b", Values: []float32{1, 0}},
			}}
			if err := write(dir, original); err != nil {
				t.Fatal(err)
			}
			car, release, err := ReadSearch(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			if car.searchData == nil {
				t.Fatal("expected mapped plaintext reader")
			}
			hits := []search.Hit{
				{Session: model.Session{Harness: "claude", ID: "a"}, Score: 1},
				{Session: model.Session{Harness: "claude", ID: "b"}, Score: 1},
			}
			entered, resume := make(chan struct{}), make(chan struct{})
			var resumeOnce, enteredOnce sync.Once
			unblock := func() { resumeOnce.Do(func() { close(resume) }) }
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				enteredOnce.Do(func() { close(entered) })
				<-resume
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": [][]float32{{1, 0}}})
			}))
			defer srv.Close()
			defer unblock()
			client := &Client{URL: srv.URL, Model: "probe", HTTP: srv.Client()}
			result := make(chan error, 1)
			workerDone := make(chan struct{})
			ctx, cancel := context.WithCancel(t.Context())
			defer func() { unblock(); cancel(); <-workerDone }()
			go func() {
				defer close(workerDone)
				out, _, err := RerankAndFuse(ctx, "", hits, search.Options{Query: "test"}, car, client)
				if len(out) != 0 {
					result <- errors.New("invalidated mapping returned results")
					return
				}
				result <- err
			}()
			select {
			case <-entered:
			case <-time.After(10 * time.Second):
				t.Fatal("query did not enter local provider")
			}
			const pass = "test-passphrase-123"
			if overlap {
				migrationEntered, migrationResume := make(chan struct{}), make(chan struct{})
				var once sync.Once
				unpause := func() { once.Do(func() { close(migrationResume) }) }
				defer unpause()
				const hook = "aaa-search-transition-test"
				vault.RegisterMigrator(hook, func(d string, _ []byte) error {
					if d == dir {
						close(migrationEntered)
						<-migrationResume
					}
					return nil
				})
				defer vault.RegisterMigrator(hook, func(string, []byte) error { return nil })
				initResult := make(chan error, 1)
				initDone := make(chan struct{})
				defer func() { unpause(); <-initDone }()
				go func() { defer close(initDone); _, err := vault.Init(dir, pass, 0); initResult <- err }()
				select {
				case <-migrationEntered:
				case err := <-initResult:
					t.Fatalf("init stopped before sidecar migration: %v", err)
				case <-time.After(10 * time.Second):
					t.Fatal("init did not reach pre-migration gate")
				}
				lockErr := vault.Lock(dir, pass)
				unpause()
				initErr := <-initResult
				if lockErr != nil || initErr != nil {
					t.Fatalf("init/lock: %v / %v", initErr, lockErr)
				}
			} else {
				if _, err := vault.Init(dir, pass, 0); err != nil {
					t.Fatal(err)
				}
				if err := vault.Lock(dir, pass); err != nil {
					t.Fatal(err)
				}
			}
			unblock()
			select {
			case err := <-result:
				if !errors.Is(err, errSearchSnapshotChanged) {
					t.Fatalf("active mapped query: %v, want snapshot invalidation", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("query did not finish")
			}
			if hits[0].Session.ID != "a" || hits[0].Score != 1 || hits[1].Score != 1 {
				t.Fatal("failed rerank mutated original lexical results")
			}
			if _, done, err := ReadSearch(dir); !errors.Is(err, vault.ErrLocked) {
				done()
				t.Fatalf("new query after lock: %v", err)
			}
		})
	}
}
