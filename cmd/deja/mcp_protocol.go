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

	// mcpCacheTTLMs is 0: an answer is stale as soon as it is served. The
	// instructions, the tool description and the resources vary by client and
	// working directory, and every client of one installation shares its
	// token, so a reused answer could describe another client's setup.
	mcpCacheTTLMs = 0
	// mcpCacheScope is private: a result carries one person's sessions.
	mcpCacheScope = "private"
)

// mcpCacheableMethods are the methods whose complete results carry the
// caching hints the 2026-07-28 spec requires (SEP-2549). A strict client
// validates each as CacheableResult, with ttlMs and cacheScope required, and
// refuses the server when one is missing.
var mcpCacheableMethods = map[string]bool{
	"server/discover":          true,
	"tools/list":               true,
	"prompts/list":             true,
	"resources/list":           true,
	"resources/templates/list": true,
	"resources/read":           true,
}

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

// modernMCPResult gives a successful result the fields its request's protocol
// version adds to every result: the 2026-07-28 ones when the request carries
// that version, none for a legacy request. Every success reply passes here,
// whichever code wrote it: a strict client validates each as that version's
// result type.
func modernMCPResult(req rpcRequest, res any, serverName string) any {
	meta, _ := parseMCPRequestMeta(req.Params)
	if meta.protocolVersion != mcpModernProtocolVersion {
		return res
	}
	return wrapModernMCPResult(res, serverName, req.Method)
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

// addMCPCacheHints sets the two fields a cacheable result must carry.
func addMCPCacheHints(out map[string]any) {
	out["ttlMs"] = mcpCacheTTLMs
	out["cacheScope"] = mcpCacheScope
}

// mcpDiscoverResult answers server/discover. The method exists only in
// 2026-07-28, so its reply has that version's shape whoever asks, and the
// caching hints are set here rather than left to the handler's wrapper.
func mcpDiscoverResult(capabilities map[string]any, instructions, serverName string) map[string]any {
	out := map[string]any{
		"resultType":        "complete",
		"supportedVersions": slices.Clone(mcpSupportedVersions),
		"capabilities":      capabilities,
		"_meta": map[string]any{
			mcpMetaServerInfo: mcpServerInfoMeta(serverName),
		},
	}
	addMCPCacheHints(out)
	if instructions != "" {
		out["instructions"] = instructions
	}
	return out
}

// wrapModernMCPResult gives a 2026-07-28 answer the fields that protocol
// adds to every result, plus the caching hints when method is cacheable.
func wrapModernMCPResult(res any, serverName, method string) any {
	m, ok := res.(map[string]any)
	if !ok || m == nil {
		return res
	}
	out := maps.Clone(m)
	if _, exists := out["resultType"]; !exists {
		out["resultType"] = "complete"
	}
	if mcpCacheableMethods[method] {
		addMCPCacheHints(out)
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
