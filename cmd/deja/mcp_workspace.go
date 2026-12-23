package main

import (
	"os"
	"path/filepath"
	"strings"
)

// mcpWorkingDirFor returns the workspace override bound to session, if any.
func mcpWorkingDirFor(session *mcpClientSession) string {
	if session == nil {
		return ""
	}
	session.mu.RLock()
	defer session.mu.RUnlock()
	return session.cwd
}

// mcpWorkingDir keeps shared transports scoped to each client's workspace.
func mcpWorkingDir() (string, error) {
	if cwd, ok := currentMCPWorkingDir(); ok {
		if cwd != "" {
			return cwd, nil
		}
		return os.Getwd()
	}
	if cwd := mcpWorkingDirFor(currentMCPClientSession()); cwd != "" {
		return cwd, nil
	}
	return os.Getwd()
}

func setMCPWorkingDir(cwd string) {
	session := currentMCPClientSession()
	if session == nil {
		return
	}
	if strings.TrimSpace(cwd) == "" {
		session.mu.Lock()
		session.cwd = ""
		session.mu.Unlock()
		return
	}
	if !filepath.IsAbs(cwd) {
		return
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return
	}
	cleaned := filepath.Clean(cwd)
	session.mu.Lock()
	session.cwd = cleaned
	session.mu.Unlock()
}
