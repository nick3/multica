package yunxiao

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestDynamicDirectory(t *testing.T) {
	pages := 0
	directory := make([]Project, projectsPerPage)
	for i := range directory {
		directory[i] = Project{ID: fmt.Sprintf("project-%d", i), Name: "Example"}
	}
	fixture := &fixtureReader{readFn: func(method string, args map[string]any) any {
		if method != "search_projects" || args["organizationId"] != "org" || len(args) != 3 || args["perPage"] != projectsPerPage {
			t.Fatal("unexpected project filter")
		}
		pages++
		if args["page"] == 1 {
			return directory
		}
		return []Project{{ID: "new", Name: "Example"}}
	}}
	client := Client{Scope: Scope{Organization: "org", AllProjects: true}, connection: fixture}
	names, err := client.discover(t.Context())
	if err != nil || pages != 2 || len(names) != projectsPerPage+1 || names["new"] != "Example" {
		t.Fatal("project pagination stopped early")
	}
	directory[0].ID = "new"
	if _, err := client.discover(t.Context()); err == nil {
		t.Fatal("accepted a repeated project")
	}
}

func TestDynamicAssignmentScan(t *testing.T) {
	directory := []Project{{ID: "alpha", Name: "School A"}}
	c := Client{Scope: Scope{AllProjects: true, Organization: "org", Account: "self-id", Codex: filepath.Join(t.TempDir(), "not-installed")}, Context: t.Context()}
	fixture := &fixtureReader{readFn: func(method string, args map[string]any) any {
		switch method {
		case "get_current_user":
			return map[string]string{"id": "self-id"}
		case "search_projects":
			return directory
		case "search_workitems":
			if args["assignedTo"] != "self" {
				return nil
			}
			if args["spaceId"] == "beta" {
				return nil
			}
			item := sampleItem(1)
			return map[string]any{"items": []assignment{item}, "pagination": map[string]int{"page": 1, "totalPages": 1, "total": 1}}
		}
		return nil
	}}
	c.connection = fixture
	a, err := c.Scan(t.Context())
	if err != nil || len(a.Items) != 1 || len(a.Failed) != 0 {
		t.Fatal(err)
	}
	directory = append(directory, Project{ID: "beta", Name: "School B"})
	b, err := c.Scan(t.Context())
	if err != nil || len(b.Items) != 1 || len(b.Spaces) != 2 || len(b.Failed) != 1 || b.Failed[0] != "School B" {
		t.Fatal("partial project incorrectly included", err)
	}
}

func TestAssignmentLeadAccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/workbench/assignment" || r.Header.Get("Authorization") != "Bearer mat_sample" || r.Header.Get("X-Workspace-ID") != "workspace" {
			w.WriteHeader(403)
			return
		}
		fmt.Fprint(w, `{"project_id":"product","organization":"org","space":"alpha","item":"item-1"}`)
	}))
	defer server.Close()
	t.Setenv("MULTICA_SERVER_URL", server.URL)
	t.Setenv("MULTICA_TOKEN", "mat_sample")
	t.Setenv("MULTICA_WORKSPACE_ID", "workspace")
	reads := 0
	c := Client{Context: t.Context(), Scope: Scope{TaskProject: "product", Workspace: "workspace", Server: server.URL, Organization: "org", Account: "self-id"}, connection: &fixtureReader{readFn: func(method string, args map[string]any) any {
		reads++
		switch method {
		case "get_current_user":
			return map[string]string{"id": "self-id"}
		case "get_work_item":
			return sampleItem(1)
		case "list_work_item_comments":
			return []map[string]string{}
		}
		return nil
	}}}
	for _, test := range []struct{ method, raw string }{{ProjectsTool, "{}"}, {ListTool, `{"space":"alpha"}`}, {DetailTool, `{"space":"beta","item":"item-1"}`}, {DetailTool, `{"space":"alpha","item":"item-2"}`}} {
		if _, err := c.Call(test.method, []byte(test.raw)); err == nil || reads != 0 {
			t.Fatal("lead accessed an unrelated assignment")
		}
	}
	raw := []byte(`{"space":"alpha","item":"item-1"}`)
	if _, err := c.Call(DetailTool, raw); err != nil || reads != 3 {
		t.Fatal(err)
	}
	c.Scope.TaskProject = "other"
	if _, err := c.Call(DetailTool, raw); err == nil || reads != 3 {
		t.Fatal("product mismatch")
	}
}
