package main

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

const (
	mcpModernProtocolVersion = "2026-07-28"
	mcpProtocolVersion       = "2025-11-25"
	mcpMetaProtocolVersion   = "io.modelcontextprotocol/protocolVersion"
	mcpMetaClientInfo        = "io.modelcontextprotocol/clientInfo"
	mcpMetaServerInfo        = "io.modelcontextprotocol/serverInfo"
)

var (
	mcpLegacyVersions    = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}
	mcpSupportedVersions = []string{"2026-07-28", "2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}
)

func negotiateLegacyMCPVersion(requested string) string {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return mcpProtocolVersion
	}
	if slices.Contains(mcpLegacyVersions, requested) {
		return requested
	}
	return mcpProtocolVersion
}

type mcpRequestMeta struct {
	hasProtocolVersion   bool
	protocolVersion      string
	protocolVersionValid bool
	clientName           string
	clientToken          string
	cwd                  string
}

func parseMCPRequestMeta(params json.RawMessage) (mcpRequestMeta, bool) {
	var p struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	if len(params) == 0 || json.Unmarshal(params, &p) != nil || p.Meta == nil {
		return mcpRequestMeta{}, false
	}
	var meta mcpRequestMeta
	if rawVer, ok := p.Meta[mcpMetaProtocolVersion]; ok {
		meta.hasProtocolVersion = true
		var ver string
		if json.Unmarshal(rawVer, &ver) == nil {
			ver = strings.TrimSpace(ver)
			if ver != "" {
				meta.protocolVersion = ver
				meta.protocolVersionValid = true
			}
		}
	}
	if rawInfo, ok := p.Meta[mcpMetaClientInfo]; ok {
		var info struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(rawInfo, &info) == nil {
			meta.clientName = strings.TrimSpace(info.Name)
		}
	}
	for _, key := range []string{"clientToken", "dejaClientToken"} {
		if rawTok, ok := p.Meta[key]; ok && meta.clientToken == "" {
			var tok string
			if json.Unmarshal(rawTok, &tok) == nil {
				meta.clientToken = strings.TrimSpace(tok)
			}
		}
	}
	if rawCWD, ok := p.Meta["dejaCwd"]; ok {
		var cwd string
		if json.Unmarshal(rawCWD, &cwd) == nil {
			meta.cwd = cwd
		}
	}
	return meta, true
}

func validateMCPMetaProtocol(meta mcpRequestMeta) (any, int, string) {
	if !meta.hasProtocolVersion {
		return nil, 0, ""
	}
	if !meta.protocolVersionValid || meta.protocolVersion != mcpModernProtocolVersion {
		return map[string]any{
			"supported": slices.Clone(mcpSupportedVersions),
			"requested": meta.protocolVersion,
		}, -32022, "Unsupported protocol version"
	}
	return nil, 0, ""
}

func deriveRequestMCPSession(base *mcpClientSession, meta mcpRequestMeta) *mcpClientSession {
	derived := &mcpClientSession{parent: base}
	if base != nil {
		base.mu.RLock()
		derived.connID = base.connID
		derived.client = base.client
		derived.clientToken = base.clientToken
		derived.tokenViaHeader = base.tokenViaHeader
		derived.initialized = base.initialized
		derived.cwd = base.cwd
		derived.authed = base.authed
		base.mu.RUnlock()
	}
	if derived.connID == "" {
		derived.connID = newMCPConn()
	}
	if derived.client == "" && meta.clientName != "" {
		derived.client = meta.clientName
	}
	if !derived.tokenViaHeader && derived.clientToken == "" && meta.clientToken != "" {
		derived.clientToken = meta.clientToken
	}
	if cleaned, ok := validMCPWorkingDir(meta.cwd); ok {
		derived.cwd = cleaned
	}
	return derived
}

func mcpServerInfoMeta(serverName string) map[string]any {
	return map[string]any{
		"name":    serverName,
		"version": version,
	}
}

func mcpDiscoverResult(capabilities map[string]any, instructions, serverName string) map[string]any {
	out := map[string]any{
		"resultType":        "complete",
		"supportedVersions": slices.Clone(mcpSupportedVersions),
		"capabilities":      capabilities,
		"_meta": map[string]any{
			mcpMetaServerInfo: mcpServerInfoMeta(serverName),
		},
	}
	if instructions != "" {
		out["instructions"] = instructions
	}
	return out
}

func wrapModernMCPResult(res any, serverName string) any {
	m, ok := res.(map[string]any)
	if !ok || m == nil {
		return res
	}
	out := maps.Clone(m)
	if _, exists := out["resultType"]; !exists {
		out["resultType"] = "complete"
	}
	var metaMap map[string]any
	if existing, ok := out["_meta"].(map[string]any); ok {
		metaMap = maps.Clone(existing)
	} else {
		metaMap = make(map[string]any, 1)
	}
	metaMap[mcpMetaServerInfo] = mcpServerInfoMeta(serverName)
	out["_meta"] = metaMap
	return out
}
