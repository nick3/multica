package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"

	"github.com/multica-ai/multica/server/internal/figmadraft"
	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/spf13/cobra"
)

func init() {
	cmd := &cobra.Command{
		Use: "figma", Short: "Read scoped designs and create drafts in an approved page", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, _ := cmd.Flags().GetString("scope")
			client, err := figmadraft.New(cmd.Context(), path)
			if err != nil {
				return err
			}
			defer client.Close()
			return serveWorkbenchMCP(os.Stdin, os.Stdout, "multica-figma", client.Tools(), withActiveTask(client.Call))
		},
	}
	cmd.Flags().String("scope", "", "Private Figma scope file")
	_ = cmd.MarkFlagRequired("scope")
	mcpCmd.AddCommand(cmd)
}

// A pooled provider can keep one MCP process across runs. Resolve the
// current credentials for every call, including each page of a long read.
func withActiveTask(call func(string, json.RawMessage) (any, error)) func(string, json.RawMessage) (any, error) {
	return func(name string, raw json.RawMessage) (any, error) {
		if os.Getenv(agent.TaskEnvFileEnv) != "" {
			defer os.Unsetenv("MULTICA_TOKEN")
			if err := agent.ApplyTaskEnvFileOverlay(); err != nil || os.Getenv("MULTICA_TASK_ID") == "" {
				return nil, errors.New("no active task")
			}
		}
		return call(name, raw)
	}
}

func serveWorkbenchMCP(in io.Reader, out io.Writer, name string, tools []map[string]any, call func(string, json.RawMessage) (any, error)) error {
	reader := bufio.NewScanner(in)
	reader.Buffer(make([]byte, 65536), mcpBridgeMaxLineBytes)
	writer := bufio.NewWriter(out)
	server := map[string]string{"name": name, "version": "1.0"}
	capabilities := map[string]any{"tools": map[string]any{}}
	for reader.Scan() {
		var req struct {
			JSONRPC, Method string
			ID              json.RawMessage
			Params          struct {
				Name, ProtocolVersion string
				Arguments             json.RawMessage
			}
		}
		if json.Unmarshal(reader.Bytes(), &req) != nil || req.JSONRPC != "2.0" {
			writeBridgeError(writer, nil, -32600, "invalid request")
			continue
		}
		if len(req.ID) == 0 {
			continue
		}
		var result map[string]any
		switch req.Method {
		case "initialize":
			version := req.Params.ProtocolVersion
			if !slices.Contains([]string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25"}, version) {
				version = "2025-11-25"
			}
			result = map[string]any{"protocolVersion": version, "serverInfo": server, "capabilities": capabilities}
		case "ping":
			result = map[string]any{}
		case "tools/list":
			result = map[string]any{"tools": tools}
		case "tools/call":
			data, err := call(req.Params.Name, req.Params.Arguments)
			message, isText := data.(string)
			if err == nil && !isText {
				var raw []byte
				raw, err = json.Marshal(data)
				message = string(raw)
			}
			if err != nil {
				message = err.Error()
			}
			result = map[string]any{"isError": err != nil, "content": []map[string]string{{"type": "text", "text": message}}}
		default:
			writeBridgeError(writer, req.ID, -32601, "unsupported MCP method")
			continue
		}
		if err := json.NewEncoder(writer).Encode(map[string]any{"id": req.ID, "jsonrpc": "2.0", "result": result}); err != nil {
			return err
		}
		if err := writer.Flush(); err != nil {
			return err
		}
	}
	return reader.Err()
}
