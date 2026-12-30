package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/mcpserver"
)

// mcpClientInitialize preserves host fields, including exact JSON-RPC ids and
// authentication metadata, while attaching the launching client's directory.
func mcpClientInitialize(frame []byte, cwd, token string) ([]byte, error) {
	var message map[string]json.RawMessage
	if err := json.Unmarshal(frame, &message); err != nil {
		return nil, fmt.Errorf("mcp: invalid initialize: %w", err)
	}
	var method string
	if err := json.Unmarshal(message["method"], &method); err != nil || method == "" {
		return nil, errors.New("mcp: first client message must be initialize, server/discover, or include _meta protocolVersion")
	}
	metaCfg, _ := parseMCPRequestMeta(message["params"])
	if method != "initialize" && method != "server/discover" && !metaCfg.protocolVersionValid {
		return nil, errors.New("mcp: first client message must be initialize, server/discover, or include _meta protocolVersion")
	}
	params := make(map[string]json.RawMessage)
	if raw := message["params"]; raw != nil {
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, fmt.Errorf("mcp: invalid initialize params: %w", err)
		}
	}
	if params == nil {
		params = make(map[string]json.RawMessage)
	}
	meta := make(map[string]json.RawMessage)
	if raw := params["_meta"]; raw != nil {
		if err := json.Unmarshal(raw, &meta); err != nil {
			return nil, fmt.Errorf("mcp: invalid initialize metadata: %w", err)
		}
	}
	if meta == nil {
		meta = make(map[string]json.RawMessage)
	}
	encoded, err := json.Marshal(cwd)
	if err != nil {
		return nil, err
	}
	meta["dejaCwd"] = encoded
	if token != "" {
		encoded, err = json.Marshal("Bearer " + token)
		if err != nil {
			return nil, err
		}
		meta["authorization"] = encoded
	}
	params["_meta"], err = json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	message["params"], err = json.Marshal(params)
	if err != nil {
		return nil, err
	}
	return json.Marshal(message)
}

// connectMCPUnixSocket is a stdio client, not a second index owner. It forwards
// newline JSON-RPC to a service the user started with --unix-socket.
func connectMCPUnixSocket(ctx context.Context, socket string, r io.Reader, w io.Writer) (result error) {
	socket, err := expandMCPSocketPath(socket)
	if err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	reader := bufio.NewReader(r)
	var first []byte
	for {
		line, overlong, readErr := mcpserver.ReadLine(reader, mcpMaxFrame)
		if overlong {
			return errors.New("mcp: initialize exceeds frame limit")
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		if len(bytes.TrimSpace(line)) > 0 {
			first = line
			break
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
	}
	first, err = mcpClientInitialize(first, cwd, strings.TrimSpace(os.Getenv("DEJA_MCP_TOKEN")))
	if err != nil {
		return err
	}
	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socket)
	if err != nil {
		return fmt.Errorf("mcp: connect shared service: %w", err)
	}
	defer func() { result = errors.Join(result, conn.Close()) }()
	if _, err := fmt.Fprintln(conn, string(first)); err != nil {
		return err
	}
	sent := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(conn, reader)
		if unix, ok := conn.(*net.UnixConn); ok {
			copyErr = errors.Join(copyErr, unix.CloseWrite())
		}
		sent <- copyErr
	}()
	if _, err := io.Copy(w, conn); err != nil {
		return err
	}
	select {
	case err := <-sent:
		return err
	default:
		return nil
	}
}
