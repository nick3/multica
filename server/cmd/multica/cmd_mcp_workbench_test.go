package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/yunxiao"
	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestWorkbenchExplicitJSON(t *testing.T) {
	for _, name := range []string{"intake", "collaborate", "scope"} {
		cmd, _, err := issueCmd.Find([]string{name})
		if err != nil || cmd.Name() != name {
			t.Fatalf("missing issue %s command", name)
		}
		flag := cmd.Flags().Lookup("output")
		if flag == nil || flag.Value.Set("json") != nil || flag.Value.Set("xml") == nil {
			t.Fatalf("issue %s should accept only explicit JSON output", name)
		}
	}
}

func TestWorkbenchRelatedToolScope(t *testing.T) {
	for _, scope := range []yunxiao.Scope{{AllProjects: true}, {AllProjects: true, ReadRelated: true}, {TaskProject: "product"}} {
		listed := false
		for _, tool := range assignmentTools(scope) {
			if tool["name"] == yunxiao.RelatedTool {
				listed = true
			}
		}
		if listed != scope.ReadRelated {
			t.Fatal("unexpected related tool visibility")
		}
	}
}

func TestWorkbenchMCPHandshake(t *testing.T) {
	// A discovery probe must negotiate a supported session. Advertising a
	// stateless protocol to this client prevents it from loading any tools.
	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":0,"method":"server/discover"}`,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read","arguments":{}}}`,
	}, "\n")
	var out bytes.Buffer
	tools := assignmentTools(yunxiao.Scope{Spaces: map[string]string{"example": "Example"}})
	if err := serveWorkbenchMCP(strings.NewReader(requests), &out, "workbench", tools, func(name string, args json.RawMessage) (any, error) { return "plain text", nil }); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(&out)
	type response struct {
		ID     int
		Result struct {
			ProtocolVersion string
			Tools           []struct{ Annotations struct{ ReadOnlyHint bool } }
			Content         []struct{ Text string }
		}
		Error struct{ Code int }
	}
	var responses []response
	for dec.More() {
		responses = append(responses, response{})
		if err := dec.Decode(&responses[len(responses)-1]); err != nil {
			t.Fatal(err)
		}
	}
	if len(responses) != 4 || responses[0].Error.Code != -32601 || responses[1].Result.ProtocolVersion != "2025-11-25" || len(responses[2].Result.Tools) != 2 || responses[3].Result.Content[0].Text != "plain text" {
		t.Fatal("handshake or tool response was incompatible")
	}
	for _, tool := range responses[2].Result.Tools {
		if !tool.Annotations.ReadOnlyHint {
			t.Fatal("expected read-only assignments")
		}
	}
}

// A pooled provider keeps the same MCP process alive across independent runs.
// Refuse every grant so this exercise never needs a real design connector.
func TestWorkbenchMCPRefreshesDesignRun(t *testing.T) {
	if os.Getenv("MULTICA_TEST_FIGMA_CHILD") == "1" {
		t.Setenv("MULTICA_SERVER_URL", os.Getenv("MULTICA_TEST_FIGMA_API"))
		t.Setenv("MULTICA_WORKSPACE_ID", "workspace")
		t.Setenv(agent.TaskEnvFileEnv, filepath.Join(testLaunchDir, "task.json"))
		rootCmd.SetArgs([]string{"mcp", "figma", "--scope", filepath.Join(testLaunchDir, "scope.json")})
		if err := rootCmd.Execute(); err != nil {
			t.Fatal(err)
		}
		return
	}
	requests := make(chan string, 3)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Header.Get("Authorization")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer api.Close()
	dir := t.TempDir()
	scope, err := json.Marshal(map[string]any{
		"server": api.URL, "workspace": "workspace", "drafts": true,
		"codex": filepath.Join(dir, "missing"), "files": []string{"sampleFile"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scope.json"), scope, 0600); err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWorkbenchMCPRefreshesDesignRun$")
	child.Dir = dir
	child.Env = append(os.Environ(), "MULTICA_TEST_FIGMA_CHILD=1", "MULTICA_TEST_FIGMA_API="+api.URL)
	input, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		input.Close()
		if err := child.Wait(); err != nil {
			t.Error(err)
		}
	}()
	overlay := filepath.Join(dir, "task.json")
	responses := json.NewDecoder(output)
	for i, run := range []string{"first", "", "second"} {
		if run == "" {
			err = agent.ClearTaskEnvFile(overlay)
		} else {
			err = agent.WriteTaskEnvFile(overlay, map[string]string{"MULTICA_TOKEN": "mat_" + run, "MULTICA_TASK_ID": run})
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprintln(input, `{"jsonrpc":"2.0","method":"tools/call","id":1,"params":{"name":"figma_draft","arguments":{"file":"sampleFile","node":"1:2"}}}`); err != nil {
			t.Fatal(err)
		}
		var response struct{ Result struct{ IsError bool } }
		if err := responses.Decode(&response); err != nil || !response.Result.IsError {
			t.Fatalf("turn %d: expected refusal, decode error %v", i, err)
		}
		select {
		case token := <-requests:
			if run == "" || token != "Bearer mat_"+run {
				t.Fatalf("turn %d: reused credentials", i)
			}
		default:
			if run != "" {
				t.Fatalf("turn %d: missing authorization check", i)
			}
		}
	}
}

func TestWorkbenchYunxiaoReadViaTask(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var input struct{ Name, Project, Organization string }
		if r.Header.Get("Authorization") != "Bearer mat_example" || r.URL.Path != "/api/workbench/yunxiao/read" || r.Header.Get("X-Workspace-ID") != "workspace" || json.NewDecoder(r.Body).Decode(&input) != nil || input.Name != "yunxiao_read_assignment" || input.Organization != "org" || input.Project != "product" {
			t.Error("incorrect task binding")
		}
		if calls > 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		fmt.Fprint(w, `{"result":{"code":"EX-1"}}`)
	}))
	defer server.Close()
	t.Setenv("MULTICA_SERVER_URL", server.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "workspace")
	t.Setenv("MULTICA_TOKEN", "mat_example")
	c := &yunxiao.Client{Scope: yunxiao.Scope{Organization: "org", Workspace: "workspace", Server: server.URL, TaskProject: "product"}}
	read := func(name string) (any, error) {
		return readYunxiaoTask(t.Context(), c, name, json.RawMessage(`{"space":"s","item":"i"}`))
	}
	if _, err := read(yunxiao.ListTool); err == nil {
		t.Fatal("project enumeration allowed")
	}
	data, err := read(yunxiao.DetailTool)
	raw, _ := json.Marshal(data)
	if err != nil || string(raw) != `{"code":"EX-1"}` {
		t.Fatal("unexpected result", err)
	}
	if _, err = read(yunxiao.DetailTool); err == nil || calls != 2 {
		t.Fatal("service failure should not fall back")
	}
}

func TestWorkbenchYunxiaoProposalCannotChooseRecipient(t *testing.T) {
	requests := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mat_test" {
			t.Error("expected a task")
		}
		switch r.URL.Path {
		case "/api/workbench/assignment":
			fmt.Fprint(w, `{"project_id":"product","version":23}`)
		case "/api/workbench/yunxiao/writeback":
			var in struct {
				Action, Issue string
				Version       int
				Draft         struct{ Kind string }
			}
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Action != "propose" || in.Issue != "" || in.Version != 23 || in.Draft.Kind != "comment" {
				t.Error("unbound proposal")
			}
			requests++
			fmt.Fprint(w, `{"acknowledged":true}`)
		default:
			t.Error("unexpected endpoint")
		}
	}))
	defer s.Close()
	t.Setenv("MULTICA_SERVER_URL", s.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws")
	t.Setenv("MULTICA_TOKEN", "mat_test")
	c := &yunxiao.Client{Scope: yunxiao.Scope{TaskProject: "product", Server: s.URL, Workspace: "ws"}}
	body := json.RawMessage(`{"kind":"comment","text":"review"}`)
	if _, err := readYunxiaoTask(t.Context(), c, proposalTool, body); err == nil {
		t.Fatal("not enabled")
	}
	c.Scope.Proposals = true
	if _, err := readYunxiaoTask(t.Context(), c, proposalTool, body); err != nil || requests != 1 {
		t.Fatal("proposal", err)
	}
}
