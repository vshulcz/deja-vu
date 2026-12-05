package main

import (
	"os"
	"path/filepath"
)

// mcpWorkingDir keeps shared transports scoped to each client's workspace.
func mcpWorkingDir() (string, error) {
	if session := currentMCPClientSession(); session != nil {
		session.mu.RLock()
		cwd := session.cwd
		session.mu.RUnlock()
		if cwd != "" {
			return cwd, nil
		}
	}
	return os.Getwd()
}

func setMCPWorkingDir(cwd string) {
	session := currentMCPClientSession()
	if session == nil || !filepath.IsAbs(cwd) {
		return
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return
	}
	session.mu.Lock()
	session.cwd = filepath.Clean(cwd)
	session.mu.Unlock()
}
