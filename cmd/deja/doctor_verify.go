package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/proc"
)

type doctorVerifyRow struct {
	Target  string `json:"target"`
	Path    string `json:"path"`
	Status  string `json:"status"`
	Tools   int    `json:"tools,omitempty"`
	Message string `json:"message,omitempty"`
}

type doctorVerifyReport struct {
	SchemaVersion int               `json:"schema_version"`
	Verify        []doctorVerifyRow `json:"verify"`
}

func runDoctorVerify(dir string, jsonOut bool, stdout io.Writer) error {
	configs := doctorMCPConfigs()
	rows := []doctorVerifyRow{}
	probeCache := map[string]doctorVerifyRow{}

	for _, c := range configs {
		if !doctorExists(c.path) || !c.wired(c.path) {
			continue
		}
		if missing := dejaCommandMissing(c.path); missing != "" {
			rows = append(rows, doctorVerifyRow{
				Target:  c.name,
				Path:    c.path,
				Status:  "missing-binary",
				Message: fmt.Sprintf("configured binary %s does not exist", missing),
			})
			continue
		}
		if dejaEntrySwitchedOff(c.name, c.path) || doctorMCPSwitchedOff(c.name) != "" {
			rows = append(rows, doctorVerifyRow{
				Target:  c.name,
				Path:    c.path,
				Status:  "disabled",
				Message: "MCP server entry is switched off in agent config",
			})
			continue
		}
		bin := wiredDejaBinary(c.path)
		cached, ok := probeCache[bin]
		if !ok {
			cached = probeMCPCallThrough(dir, bin)
			probeCache[bin] = cached
		}
		rows = append(rows, doctorVerifyRow{
			Target:  c.name,
			Path:    c.path,
			Status:  cached.Status,
			Tools:   cached.Tools,
			Message: cached.Message,
		})
	}

	broken := 0
	for _, r := range rows {
		if r.Status != "ok" {
			broken++
		}
	}

	if jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(doctorVerifyReport{
			SchemaVersion: jsonout.Version,
			Verify:        rows,
		}); err != nil {
			return err
		}
		if broken > 0 {
			return fmt.Errorf("%w: %d target(s) failed MCP verification", errAlreadySaid, broken)
		}
		return nil
	}

	if len(rows) == 0 {
		fmt.Fprintln(stdout, "No wired MCP targets found. Run `deja install <agent>` to wire an agent.")
		return nil
	}

	for _, r := range rows {
		if r.Status == "ok" {
			fmt.Fprintf(stdout, "  %-14s ok (%d tools)  %s\n", r.Target, r.Tools, reportPath(r.Path))
		} else {
			fmt.Fprintf(stdout, "  %-14s %-14s %s — %s\n", r.Target, r.Status, reportPath(r.Path), r.Message)
		}
	}
	if broken > 0 {
		fmt.Fprintf(stdout, "\n%d target(s) cannot complete MCP call-through; run `deja install <target>` to rewrite the entry.\n", broken)
		return exitStatus(1)
	}
	return nil
}

func probeMCPCallThrough(dir, bin string) doctorVerifyRow {
	const req = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"deja-doctor-verify","version":"1.0"}}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}` + "\n"

	var out bytes.Buffer
	selfExe, _ := os.Executable()
	useInProcess := bin == "" || bin == selfExe || strings.HasSuffix(bin, ".test") || strings.HasSuffix(bin, ".test.exe")
	if !useInProcess {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := proc.CommandContext(ctx, bin, "mcp")
		cmd.Stdin = strings.NewReader(req)
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			return doctorVerifyRow{
				Status:  "broken-handshake",
				Message: fmt.Sprintf("mcp server exited with error: %v", err),
			}
		}
	} else {
		if err := serveMCP(dir, strings.NewReader(req), &out); err != nil {
			return doctorVerifyRow{
				Status:  "broken-handshake",
				Message: fmt.Sprintf("mcp server failed: %v", err),
			}
		}
	}

	var initOK bool
	var toolCount int
	for line := range strings.SplitSeq(strings.TrimSpace(out.String()), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var resp struct {
			ID     int `json:"id"`
			Result struct {
				ProtocolVersion string            `json:"protocolVersion"`
				Tools           []json.RawMessage `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			continue
		}
		if resp.ID == 1 && resp.Result.ProtocolVersion != "" {
			initOK = true
		}
		if resp.ID == 2 && len(resp.Result.Tools) > 0 {
			toolCount = len(resp.Result.Tools)
		}
	}
	if !initOK || toolCount == 0 {
		return doctorVerifyRow{
			Status:  "broken-handshake",
			Message: "mcp server did not return tools on stdio",
		}
	}
	return doctorVerifyRow{
		Status: "ok",
		Tools:  toolCount,
	}
}
