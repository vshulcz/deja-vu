package main

import (
	"bytes"
	"fmt"
	"os"
)

// `deja install --dry-run` runs every writer as usual and stops each one just
// before the disk: what it would write is recorded in dryRunPlan and kept in
// dryRunFiles, where later reads find it. Hooks and the status line edit the
// same settings file, and the second edit must see the first even though
// neither reaches disk, or the preview would differ from the install (#6786).
var (
	installDryRun bool
	dryRunTarget  string
	dryRunPlan    []installStep
	dryRunFiles   map[string][]byte
)

type installStep struct{ target, action, path string }

func recordInstallStep(action, path string) {
	dryRunPlan = append(dryRunPlan, installStep{dryRunTarget, action, path})
}

func previewWrite(path string, next []byte, created bool) string {
	action := "updated"
	if created {
		action = "created"
	}
	dryRunFiles[path] = bytes.Clone(next)
	recordInstallStep(action, path)
	return action
}

func installMkdirAll(dir string) error {
	if installDryRun {
		return nil
	}
	return os.MkdirAll(dir, 0o755)
}

func installReadFile(path string) ([]byte, error) {
	if b, ok := dryRunFiles[path]; ok {
		if b == nil {
			return nil, os.ErrNotExist
		}
		return bytes.Clone(b), nil
	}
	return os.ReadFile(path)
}

func installRemove(path string) error {
	if !installDryRun {
		return os.Remove(path)
	}
	if _, err := installReadFile(path); err != nil {
		return err
	}
	dryRunFiles[path] = nil
	recordInstallStep("removed", path)
	return nil
}

func printInstallPlan() {
	verbs := map[string]string{"created": "create", "updated": "update", "removed": "remove", "run": "run"}
	var targets []string
	groups := map[string][]installStep{}
	for _, s := range dryRunPlan {
		if _, ok := groups[s.target]; !ok {
			targets = append(targets, s.target)
		}
		groups[s.target] = append(groups[s.target], s)
	}
	for _, t := range targets {
		seen := map[string]bool{}
		for _, s := range groups[t] {
			// A later edit to a file created here is still one creation (#6786).
			if s.action == "unchanged" || seen[s.path] {
				continue
			}
			seen[s.path] = true
			fmt.Printf("%s: would %s %s\n", t, verbs[s.action], shortHome(s.path))
		}
		if len(seen) == 0 {
			fmt.Printf("%s: unchanged\n", t)
		}
	}
	fmt.Fprintln(os.Stderr, "dry run: nothing was written and no index was built — run it again without --dry-run to apply")
}

// beginInstallPreview turns on --dry-run for one runInstall. Reading recall is
// part of writing some targets (Goose's hints), and on a cache miss that read
// starts a detached index build; a preview builds nothing (#6786).
func beginInstallPreview(preview bool) func() {
	if !preview {
		return func() {}
	}
	leave := enterReadOnlyEval()
	installDryRun = true
	dryRunTarget = "deja"
	dryRunFiles = map[string][]byte{}
	return func() {
		leave()
		installDryRun = false
		dryRunTarget = ""
		dryRunPlan = nil
		dryRunFiles = nil
	}
}
