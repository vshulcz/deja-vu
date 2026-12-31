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

func validMCPWorkingDir(cwd string) (string, bool) {
	if strings.TrimSpace(cwd) == "" || !filepath.IsAbs(cwd) {
		return "", false
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return "", false
	}
	return filepath.Clean(cwd), true
}

func setMCPWorkingDirFor(session *mcpClientSession, cwd string) {
	if session == nil {
		return
	}
	if strings.TrimSpace(cwd) == "" {
		session.mu.Lock()
		session.cwd = ""
		session.mu.Unlock()
		return
	}
	cleaned, ok := validMCPWorkingDir(cwd)
	if !ok {
		return
	}
	session.mu.Lock()
	session.cwd = cleaned
	session.mu.Unlock()
}

func setMCPWorkingDir(cwd string) {
	setMCPWorkingDirFor(currentMCPClientSession(), cwd)
}
