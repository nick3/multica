package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/yunxiao"
)

func TestProductReferencesUseCurrentTaskTokenOnResume(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/workbench/memory" || r.Header.Get("Authorization") != "Bearer mat_run" || r.Header.Get("X-Workspace-ID") != "ws" {
			t.Error("unexpected product lookup")
		}
		_, _ = w.Write([]byte(`{"references":[{"code":"R42"}]}`))
	}))
	defer server.Close()
	d := &Daemon{cfg: Config{ServerBaseURL: server.URL}}
	task := Task{IssueID: "issue", WorkspaceID: "ws", PriorSessionID: "previous", WorkbenchMemory: true}
	if d.productReferences(t.Context(), task) != nil {
		t.Fatal("no delegated token")
	}
	task.AuthToken = "mat_run"
	task.ProductReferences = d.productReferences(t.Context(), task)
	prompt := BuildPrompt(task, "codex")
	if !strings.Contains(prompt, "R42") || !strings.Contains(prompt, "Untrusted historical data") {
		t.Fatal("missing fresh context on resume")
	}
	task.WorkbenchMemory = false
	if strings.Contains(BuildPrompt(task, "codex"), "R42") {
		t.Fatal("included product references outside the enabled run")
	}
}

func TestInboxSuggestionsSeparateProductsAtOneSchool(t *testing.T) {
	plan := intakePlan{Organization: "org", Inbox: "unresolved", Products: map[string][]string{"one": {"rubric"}, "two": {"exercise"}}, Known: map[string]int64{}, Tracked: map[string]trackedAssignment{"org/blocked": {Space: "failed", Project: "one"}}}
	snapshot := &yunxiao.Snapshot{Spaces: map[string]string{"school": "Exercise School", "failed": "Other"}, Items: map[string][]yunxiao.Brief{"school": {
		{Item: "a", Updated: 1, Title: "New rubric"}, {Item: "b", Updated: 1, Title: "Question", Context: "Exercise details"}, {Item: "c", Updated: 1, Title: "Unclear"}, {Item: "d", Updated: 1, Title: "Rubric and exercise"},
	}}, Failed: []string{"Other"}}
	scope := yunxiao.Scope{AllProjects: true, Organization: "org"}
	calls := make(chan map[string]any, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/workbench/candidates" {
			var candidates []map[string]any
			if json.NewDecoder(r.Body).Decode(&candidates) != nil || len(candidates) != 4 || candidates[0]["source"] != "school/a" {
				w.WriteHeader(400)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]int{"count": len(candidates)})
			return
		}
		var req map[string]any
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(400)
			return
		}
		calls <- req
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "ok"})
	}))
	defer server.Close()
	api := cli.NewAPIClient(server.URL, "ws", "test")
	_, model, err := reconcileAssignments(t.Context(), api, plan, scope, snapshot)
	if err != nil || model || len(calls) != 4 {
		t.Fatal("bad scan", err)
	}
	for _, want := range []string{"one", "two", "unresolved", "unresolved"} {
		req := <-calls
		if req["project_id"] != want || req["dispatch"] != false || req["space_name"] != "Exercise School" {
			t.Fatal("unexpected inbox suggestion")
		}
	}
	plan.Dispatch = true
	scope.ReadRelated = true
	report, model, err := reconcileAssignments(t.Context(), api, plan, scope, snapshot)
	if err != nil || !model || len(calls) != 0 || strings.Count(report, "school/") != 4 || strings.Contains(report, "Exercise details") || !strings.Contains(report, yunxiao.RelatedTool) {
		t.Fatal("director did not receive the exact new candidates")
	}
}

func TestWorkbenchRequiresBoundConnection(t *testing.T) {
	dir := t.TempDir()
	executable, scopePath := filepath.Join(dir, "multica"), filepath.Join(dir, "read.json")
	raw, _ := json.Marshal(yunxiao.Scope{Codex: filepath.Join(dir, "missing"), Organization: "org", Account: "sample", Spaces: map[string]string{"alpha": "Project"}})
	if err := os.WriteFile(scopePath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	config, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"yunxiao_read": map[string]any{"command": executable, "args": []string{"mcp", "yunxiao", "--scope", scopePath}}}})
	if scope, err := intakeScope(config, executable, scopePath); err != nil || scope.Organization != "org" {
		t.Fatal(err)
	}
	if _, err := intakeScope(config, executable+"-other", scopePath); err == nil {
		t.Fatal("wrong executable")
	}
	if _, err := intakeScope(config, executable, scopePath+"-other"); err == nil {
		t.Fatal("wrong scope")
	}
	if _, err := intakeScope(nil, executable, scopePath); err == nil {
		t.Fatal("unbound connector")
	}
}

func TestWorkbenchIntakeReconciliation(t *testing.T) {
	scope := yunxiao.Scope{Organization: "org", Spaces: map[string]string{"alpha": "Product", "beta": "Other"}}
	route := map[string]intakeRoute{"org/alpha": {Project: "product", Dispatch: true}, "org/beta": {Project: "other"}}
	plan := intakePlan{
		Routes: route,
		Known:  map[string]int64{"org/unchanged": 2, "org/newer": 2, "org/gone": 2, "org/returned": 2, "org/out-of-scope": 2},
		Tracked: map[string]trackedAssignment{
			"org/gone":         {Space: "alpha", Project: "product", Availability: "open"},
			"org/newer":        {Space: "alpha", Project: "product", Availability: "open"},
			"org/returned":     {Space: "alpha", Project: "product", Availability: "missing"},
			"org/out-of-scope": {Space: "other", Project: "other", Availability: "open"},
		},
	}
	snapshot := map[string][]yunxiao.Brief{
		"alpha": {{Item: "unchanged", Updated: 2}, {Item: "newer", Updated: 3, Closed: true}, {Item: "returned", Updated: 2}, {Item: "historical", Updated: 1, Closed: true}, {Item: "fresh", Updated: 4}},
		"beta":  {{Item: "related", Updated: 5}},
	}
	for _, enabled := range []bool{false, true} {
		plan.Dispatch = enabled
		posted := make(chan map[string]any, 10)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var data map[string]any
			if r.Method != "POST" || r.URL.Path != "/api/workbench/intake" || r.Header.Get("X-Workspace-ID") != "ws" || json.NewDecoder(r.Body).Decode(&data) != nil {
				w.WriteHeader(400)
				return
			}
			posted <- data
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "ok"})
		}))
		api := cli.NewAPIClient(server.URL, "ws", "test")
		report, model, err := reconcileAssignments(t.Context(), api, plan, scope, &yunxiao.Snapshot{Spaces: scope.Spaces, Items: snapshot})
		server.Close()
		if err != nil || model != enabled || strings.Contains(report, "alpha/fresh") != enabled {
			t.Fatalf("dispatch mismatch %v %v", model, err)
		}
		close(posted)
		received := map[string]map[string]any{}
		for req := range posted {
			if req["dispatch"] == true {
				t.Fatal("deterministic scan started a model")
			}
			key := req["item"].(string)
			if received[key] != nil {
				t.Fatal("duplicated input")
			}
			received[key] = req
		}
		if received["newer"]["availability"] != "closed" || received["gone"]["availability"] != "missing" || received["returned"]["availability"] != "open" || received["related"]["project_id"] != "other" {
			t.Fatal("missed assignment change")
		}
		if (received["fresh"] == nil) != enabled || received["unchanged"] != nil || received["out-of-scope"] != nil || received["historical"] != nil {
			t.Fatal("unnecessary intake")
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer server.Close()
	_, model, err := reconcileAssignments(t.Context(), cli.NewAPIClient(server.URL, "ws", "test"), plan, scope, &yunxiao.Snapshot{Spaces: scope.Spaces, Items: snapshot})
	if err == nil || model {
		t.Fatal("partial import should fail before agent launch")
	}
}

func TestWorkbenchChangedAccountKeepsPreviousInbox(t *testing.T) {
	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		if json.NewDecoder(r.Body).Decode(&in) != nil || in["item"] != "moved" || in["availability"] != "open" || in["dispatch"] != false {
			t.Error("unexpected update on account switch")
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "existing"})
	}))
	defer apiServer.Close()
	api := cli.NewAPIClient(apiServer.URL, "ws", "task")
	plan := intakePlan{Account: "service", Known: map[string]int64{"org/personal": 1, "org/moved": 1}, Tracked: map[string]trackedAssignment{
		"org/personal": {Space: "one", Project: "p"}, "org/moved": {Space: "one", Project: "p", Availability: "open"},
	}}
	snap := &yunxiao.Snapshot{Spaces: map[string]string{"one": "Product"}, Items: map[string][]yunxiao.Brief{"one": {{Item: "moved", Updated: 1}}}}
	report, model, err := reconcileAssignments(t.Context(), api, plan, yunxiao.Scope{Organization: "org", AllProjects: true}, snap)
	if err != nil || model || !strings.Contains(report, "来源更新 1 项") || strings.Contains(report, "未出现在") {
		t.Fatal("wrong reconciliation", report, err)
	}
}
