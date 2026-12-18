package sources

import "testing"

func TestIsRefSwitchCommand(t *testing.T) {
	tests := []struct {
		name string
		cmd  string
		want bool
	}{
		// Positive switch cases
		{name: "simple switch", cmd: "git switch main", want: true},
		{name: "quiet switch", cmd: "git switch -q main", want: true},
		{name: "switch double dash target", cmd: "git switch -q -- main", want: true},
		{name: "create branch switch", cmd: "git switch -c feat/new", want: true},
		{name: "force create branch switch", cmd: "git switch -C feat/new", want: true},
		{name: "detach switch", cmd: "git switch --detach HEAD~1", want: true},
		{name: "short detach switch", cmd: "git switch -d abc123", want: true},
		{name: "previous branch switch", cmd: "git switch -", want: true},
		{name: "redirected switch", cmd: "git switch -q main 2>/dev/null", want: true},
		{name: "chained switch", cmd: "pytest -q && git switch -q main", want: true},
		{name: "same dir dash C dot", cmd: "git -C . switch -q main", want: true},
		{name: "env and pager flags", cmd: "GIT_PAGER=cat git --no-pager -c core.fsmonitor=false switch main", want: true},
		{name: "literal bash -lc wrapper", cmd: `bash -lc "git switch -q main"`, want: true},

		// Positive checkout cases
		{name: "checkout branch", cmd: "git checkout main", want: true},
		{name: "checkout trailing double dash", cmd: "git checkout main --", want: true},
		{name: "checkout previous", cmd: "git checkout -", want: true},
		{name: "checkout new branch", cmd: "git checkout -b feat/new", want: true},
		{name: "checkout force new branch", cmd: "git checkout -B feat/new", want: true},
		{name: "checkout detach", cmd: "git checkout --detach HEAD~2", want: true},
		{name: "checkout quiet detach", cmd: "git checkout -qd HEAD", want: true},
		{name: "checkout orphan", cmd: "git checkout --orphan clean-start", want: true},

		// Negative cases (must NOT reset branch)
		{name: "empty", cmd: "", want: false},
		{name: "checkout dash dash alone", cmd: "git checkout --", want: false},
		{name: "checkout dash dash file", cmd: "git checkout -- main.go", want: false},
		{name: "checkout ref dash dash file", cmd: "git checkout HEAD -- src/app.go", want: false},
		{name: "checkout dot", cmd: "git checkout .", want: false},
		{name: "checkout rel path", cmd: "git checkout ./file.txt", want: false},
		{name: "checkout two positionals", cmd: "git checkout main README.md", want: false},
		{name: "checkout patch", cmd: "git checkout -p main.go", want: false},
		{name: "switch help", cmd: "git switch --help", want: false},
		{name: "switch bare", cmd: "git switch", want: false},
		{name: "switch bare dash dash", cmd: "git switch -q --", want: false},
		{name: "other repo dash C", cmd: "git -C ../other switch main", want: false},
		{name: "other repo cd", cmd: "cd /other && git switch -q main", want: false},
		{name: "other repo git-dir", cmd: "git --git-dir=/tmp/repo/.git switch main", want: false},
		{name: "other repo work-tree", cmd: "git --work-tree=/tmp/repo switch main", want: false},
		{name: "echo quoted", cmd: `echo "git switch -q main"`, want: false},
		{name: "wrapped echo quoted", cmd: `bash -lc "echo 'git switch -q main'"`, want: false},
		{name: "wrapped checkout file", cmd: `bash -lc "git checkout -- file"`, want: false},
		{name: "nested wrapper depth limit", cmd: `bash -lc "bash -lc 'git switch -q main'"`, want: false},
		{name: "wrapped command substitution", cmd: `bash -lc "git switch -q $(branch)"`, want: false},
		{name: "wrapped backtick", cmd: "bash -lc 'git switch -q `branch`'", want: false},
		{name: "rg quoted", cmd: `rg "git switch" internal/`, want: false},
		{name: "git status", cmd: "git status --short", want: false},
		{name: "git branch create without switch", cmd: "git branch feat/other", want: false},
		{name: "pytest filter name", cmd: "pytest -k 'git switch'", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsRefSwitchCommand(tc.cmd); got != tc.want {
				t.Fatalf("IsRefSwitchCommand(%q) = %v, want %v", tc.cmd, got, tc.want)
			}
		})
	}
}

func TestClassifyRefSwitchInDir(t *testing.T) {
	tests := []struct {
		name string
		cmd  string
		cwd  string
		want RefSwitchKind
	}{
		{name: "standalone switch", cmd: "git switch -q main", cwd: "/atlas", want: RefSwitchStandalone},
		{name: "standalone failed missing branch", cmd: "git switch -q missing-branch", cwd: "/atlas", want: RefSwitchStandalone},
		{name: "failed before and switch", cmd: "false && git switch -q main", cwd: "/atlas", want: RefSwitchStandalone},
		{name: "compound and false", cmd: "git switch -q main && false", cwd: "/atlas", want: RefSwitchCompound},
		{name: "compound and pytest", cmd: "git switch -q main && pytest -q", cwd: "/atlas", want: RefSwitchCompound},
		{name: "compound semicolon echo", cmd: "git switch -q main; echo ready", cwd: "/atlas", want: RefSwitchCompound},
		{name: "compound and echo", cmd: "git switch -q main && echo ready", cwd: "/atlas", want: RefSwitchCompound},
		{name: "compound and show-current", cmd: "git switch -q main && git branch --show-current", cwd: "/atlas", want: RefSwitchCompound},
		{name: "dash C exact cwd", cmd: "git -C /atlas switch -q main", cwd: "/atlas", want: RefSwitchStandalone},
		{name: "dash C trailing slash cwd", cmd: "git -C /atlas/ switch -q main", cwd: "/atlas", want: RefSwitchStandalone},
		{name: "dash C compact exact cwd", cmd: "git -C/atlas switch -q main", cwd: "/atlas", want: RefSwitchStandalone},
		{name: "dash C dot", cmd: "git -C . switch -q main", cwd: "/atlas", want: RefSwitchStandalone},
		{name: "dash C other", cmd: "git -C /other switch -q main", cwd: "/atlas", want: RefSwitchNone},
		{name: "dash C relative other", cmd: "git -C ../other switch -q main", cwd: "/atlas", want: RefSwitchNone},
		{name: "git-dir isolated even matching cwd", cmd: "git --git-dir=/atlas/.git switch -q main", cwd: "/atlas", want: RefSwitchNone},
		{name: "work-tree isolated even matching cwd", cmd: "git --work-tree=/atlas switch -q main", cwd: "/atlas", want: RefSwitchNone},
		{name: "cd other then switch", cmd: "cd /other && git switch -q main", cwd: "/atlas", want: RefSwitchNone},
		{name: "cd other then dash C dot", cmd: "cd /other && git -C . switch -q main", cwd: "/atlas", want: RefSwitchNone},
		{name: "cd cwd then switch", cmd: "cd /atlas && git switch -q main", cwd: "/atlas", want: RefSwitchStandalone},
		{name: "cd dot then switch", cmd: "cd . && git switch -q main", cwd: "/atlas", want: RefSwitchStandalone},
		{name: "pushd other popd switch", cmd: "pushd /other && git switch -q main && popd && git status", cwd: "/atlas", want: RefSwitchNone},
		{name: "checkout trailing double dash", cmd: "git checkout main --", cwd: "/atlas", want: RefSwitchStandalone},
		{name: "checkout file", cmd: "git checkout -- file", cwd: "/atlas", want: RefSwitchNone},
		{name: "checkout HEAD file", cmd: "git checkout HEAD -- file", cwd: "/atlas", want: RefSwitchNone},
		{name: "checkout bare double dash", cmd: "git checkout --", cwd: "/atlas", want: RefSwitchNone},
		{name: "switch double dash target", cmd: "git switch -q -- main", cwd: "/atlas", want: RefSwitchStandalone},
		{name: "literal bash -lc", cmd: `bash -lc "git switch -q main"`, cwd: "/atlas", want: RefSwitchStandalone},
		{name: "literal /usr/bin/bash -l -c", cmd: `/usr/bin/bash -l -c 'git switch -q main'`, cwd: "/atlas", want: RefSwitchStandalone},
		{name: "literal sh -ec compound", cmd: `sh -ec "git switch -q main && false"`, cwd: "/atlas", want: RefSwitchCompound},
		{name: "literal zsh -ce compound", cmd: `zsh -ce "git switch -q main; echo ok"`, cwd: "/atlas", want: RefSwitchCompound},
		{name: "literal wrapper followed by outer statement", cmd: `bash -lc "git switch -q main" && false`, cwd: "/atlas", want: RefSwitchCompound},
		{name: "literal wrapper other dir", cmd: `bash -lc "cd /other && git switch -q main"`, cwd: "/atlas", want: RefSwitchNone},
		{name: "windows lexical cwd match", cmd: `git -C c:/atlas/repo/ switch -q main`, cwd: `C:\Atlas\repo`, want: RefSwitchStandalone},
		{name: "windows lexical other dir", cmd: `git -C C:\Atlas\another switch -q main`, cwd: `C:\Atlas\repo`, want: RefSwitchNone},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyRefSwitchInDir(tc.cmd, tc.cwd); got != tc.want {
				t.Fatalf("ClassifyRefSwitchInDir(%q, %q) = %v, want %v", tc.cmd, tc.cwd, got, tc.want)
			}
		})
	}
}
