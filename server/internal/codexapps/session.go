// Package codexapps calls a private Codex Apps connection without a model turn.
package codexapps

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

type Session struct {
	process  *exec.Cmd
	stdin    io.WriteCloser
	output   *bufio.Scanner
	sequence int
	thread   string
	Tools    map[string]Tool
}

func (c *Session) Close() {
	c.stdin.Close()
	timer := time.AfterFunc(3*time.Second, func() { _ = c.process.Process.Kill() })
	defer timer.Stop()
	_ = c.process.Wait()
}

// Keep the private connector independent of the calling agent's temporary
// profile. Never load the task MCP servers recursively or forward the task token
// or the agent's custom environment to the read client.
func Open(ctx context.Context, binary string) (*Session, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, binary, "app-server", "--stdio")
	cmd.Dir = home
	for _, key := range []string{"HOME", "USER", "LOGNAME", "PATH", "LANG", "TMPDIR", "SystemRoot", "USERPROFILE", "LOCALAPPDATA", "APPDATA"} {
		if val, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+val)
		}
	}
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, errors.New("could not start the configured Codex app server")
	}
	c := &Session{process: cmd, stdin: input, output: bufio.NewScanner(stdout)}
	c.output.Buffer(make([]byte, 64<<10), 32<<20)
	if err = c.initialize(home); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Session) rpc(method string, params map[string]any, dest any) error {
	c.sequence++
	timeout := time.AfterFunc(90*time.Second, func() { _ = c.process.Process.Kill() })
	defer timeout.Stop()
	if err := json.NewEncoder(c.stdin).Encode(map[string]any{"id": c.sequence, "method": method, "params": params}); err != nil {
		return errors.New("Codex connection closed; retry the read")
	}
	for c.output.Scan() {
		var msg struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if json.Unmarshal(c.output.Bytes(), &msg) != nil {
			return errors.New("invalid response from Codex")
		}
		if msg.ID == nil {
			continue
		}
		if msg.Method != "" {
			return errors.New("the connector requires interaction; verify access in Codex")
		}
		if *msg.ID != c.sequence || len(msg.Error) > 0 || (dest != nil && json.Unmarshal(msg.Result, dest) != nil) {
			return fmt.Errorf("Codex %s failed; check the private connection", method)
		}
		return nil
	}
	return errors.New("Codex disconnected or timed out; retry the read")
}

func (c *Session) initialize(dir string) error {
	if err := c.rpc("initialize", map[string]any{"clientInfo": map[string]string{"name": "multica_workbench", "version": "1.0"}}, nil); err != nil {
		return err
	}
	if err := json.NewEncoder(c.stdin).Encode(map[string]any{"method": "initialized", "params": map[string]any{}}); err != nil {
		return err
	}
	var session struct {
		Thread struct {
			ID        string
			Ephemeral bool
			Cwd       string
		}
	}
	if err := c.rpc("thread/start", map[string]any{"cwd": dir, "ephemeral": true, "sandbox": "read-only", "approvalPolicy": "on-request"}, &session); err != nil {
		return err
	}
	if !session.Thread.Ephemeral || session.Thread.ID == "" || filepath.Clean(session.Thread.Cwd) != filepath.Clean(dir) {
		return errors.New("expected an ephemeral read session")
	}
	c.thread = session.Thread.ID
	var catalog struct {
		Data []struct {
			Name  string
			Tools map[string]Tool
		}
	}
	if err := c.rpc("mcpServerStatus/list", map[string]any{"serverName": "codex_apps", "detail": "toolsAndAuthOnly", "threadId": c.thread}, &catalog); err != nil {
		return err
	}
	for _, server := range catalog.Data {
		if server.Name == "codex_apps" {
			c.Tools = server.Tools
			return nil
		}
	}
	return errors.New("sign in to Codex Apps")
}

type Tool struct {
	Annotations struct{ ReadOnlyHint, DestructiveHint bool }
}

type Response struct {
	IsError bool
	Content []struct{ Type, Text string }
}

// Call is intentionally limited to the managed workbench integrations. The
// connector selects the method and constructs its arguments, never the caller.
func (c *Session) Call(name string, args map[string]any) (Response, error) {
	var result Response
	if _, ok := c.Tools[name]; !ok {
		return result, errors.New("the configured connection is unavailable")
	}
	err := c.rpc("mcpServer/tool/call", map[string]any{"server": "codex_apps", "threadId": c.thread, "tool": name, "arguments": args}, &result)
	return result, err
}
