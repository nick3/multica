package figmadraft

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestDraftPlanIsDataAndRetriesAreStable(t *testing.T) {
	dest := grant{Issue: "00000000-0000-4000-8000-000000000123", Version: 42, Revision: 3, File: "exampleFile", Page: "1:2"}
	text := "\");\nthrow new Error(\"arbitrary\"); //"
	request := input{File: dest.File, Node: "3:4", Name: "Review", Edits: []edit{{Node: "I3:5;6:7", Text: &text}}}
	code, err := draftCode(dest, request)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(code, text) || !strings.HasPrefix(code, compose) {
		t.Fatal("plan escaped into source code")
	}
	encoded := strings.TrimSuffix(strings.TrimPrefix(code, compose+"\nreturn await createDraft(JSON.parse("), "));")
	var envelope string
	var data struct {
		Page, Key string
		Plan      input
	}
	if json.Unmarshal([]byte(encoded), &envelope) != nil || json.Unmarshal([]byte(envelope), &data) != nil || data.Page != dest.Page || *data.Plan.Edits[0].Text != text || !strings.HasPrefix(data.Key, dest.Issue+"-42-") {
		t.Fatal("failed to round trip the plan")
	}
	dest.Revision++
	if retry, _ := draftCode(dest, request); retry != code {
		t.Fatal("metadata change duplicated a draft")
	}
	dest.Version++
	if revised, _ := draftCode(dest, request); revised == code {
		t.Fatal("new input reused old draft")
	}
	for _, bad := range []edit{{Node: "other"}, {Node: "3:6", Into: "3:5"}, {Node: "3:6", Properties: map[string]string{"__proto__": "reserved"}}} {
		request.Edits = []edit{bad}
		if _, err := draftCode(dest, request); err == nil {
			t.Fatal("bad plan accepted")
		}
	}
}

func TestDraftFileAccessFollowsTheTask(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mat_example" || r.URL.Path != "/api/workbench/design-file" {
			w.WriteHeader(403)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"file": "approvedFile"})
	}))
	defer server.Close()
	c := Client{ctx: t.Context(), scope: scope{Server: server.URL, Workspace: "ws", TaskFiles: true}}
	t.Setenv("MULTICA_TOKEN", "mat_example")
	t.Setenv("MULTICA_SERVER_URL", server.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws")
	if c.canReadFile("otherFile") || !c.canReadFile("approvedFile") {
		t.Fatal("file scope mismatch")
	}
	t.Setenv("MULTICA_TOKEN", "mat_other")
	if c.canReadFile("approvedFile") {
		t.Fatal("leaked grant across tasks")
	}
}

func TestDraftScopeBeforeConnector(t *testing.T) {
	c := Client{ctx: t.Context(), scope: scope{Codex: "missing", Files: []string{"exampleFile"}}}
	if len(c.Tools()) != 3 {
		t.Fatal("read-only connection exposed drafts")
	}
	for _, op := range []struct{ name, args string }{
		{"figma_draft", `{"file":"exampleFile","node":"1:2"}`},
		{"figma_metadata", `{"file":"otherFile","node":"1:2"}`},
		{"figma_context", `{"file":"exampleFile","node":"1:2","code":"ignored"}`},
		{"use_figma", `{"file":"exampleFile","node":"1:2"}`},
	} {
		if _, err := c.Call(op.name, []byte(op.args)); err == nil || c.apps != nil {
			t.Fatal("unexpected connector access")
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/workbench/draft" || r.Method != "GET" || r.Header.Get("X-Workspace-ID") != "ws" || r.Header.Get("Authorization") != "Bearer mat_example" {
			w.WriteHeader(403)
			return
		}
		_ = json.NewEncoder(w).Encode(grant{File: "exampleFile", Page: "1:2", SourcePage: "1:3", SourceFrame: "3:4", Issue: "00000000-0000-4000-8000-000000000123", Version: 4, Revision: 2})
	}))
	defer server.Close()
	c.scope.Server, c.scope.Workspace, c.scope.Drafts = server.URL, "ws", true
	t.Setenv("MULTICA_SERVER_URL", server.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws")
	t.Setenv("MULTICA_TOKEN", "member")
	if _, err := c.destination("exampleFile", "3:4"); err == nil {
		t.Fatal("accepted member token")
	}
	t.Setenv("MULTICA_TOKEN", "mat_example")
	if grant, err := c.destination("exampleFile", "3:4"); err != nil || grant.Page != "1:2" {
		t.Fatalf("grant: %v", err)
	}
	if _, err := c.destination("differentFile", "3:4"); err == nil {
		t.Fatal("accepted wrong file")
	}
	if _, err := c.destination("exampleFile", "4:1"); err == nil {
		t.Fatal("accepted a different source frame in the same file")
	}
	t.Setenv("MULTICA_WORKSPACE_ID", "another")
	if _, err := c.destination("exampleFile", "3:4"); err == nil {
		t.Fatal("accepted different workspace")
	}
}

func TestDraftOnSamePageRequiresExplicitGrant(t *testing.T) {
	dest := grant{File: "exampleFile", Page: "2:3", SourcePage: "2:3", SourceFrame: "3:4", Version: 1, Revision: 2, Issue: "00000000-0000-4000-8000-000000000123"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(dest) }))
	defer srv.Close()
	c := Client{ctx: t.Context(), scope: scope{Server: srv.URL, Workspace: "ws", Drafts: true}}
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws")
	t.Setenv("MULTICA_TOKEN", "mat_example")
	if _, e := c.destination(dest.File, "3:4"); e == nil {
		t.Fatal("implicit source-page grant")
	}
	dest.SamePage = true
	if _, e := c.destination(dest.File, "3:4"); e != nil {
		t.Fatal(e)
	}
	if _, e := c.destination(dest.File, "3:5"); e == nil {
		t.Fatal("sibling frame accepted")
	}
}

func TestSamePageCopyRestrictedToFreshNodes(t *testing.T) {
	t.Setenv("MULTICA_TASK_ID", "run-id")
	g := grant{SamePage: true, Page: "1:1", SourcePage: "1:1", SourceFrame: "2:1", File: "exampleFile"}
	c := Client{copies: map[string]freshCopy{"3:1": {Grant: g, Task: "run-id", Nodes: map[string]bool{"3:1": true, "3:2": true}}}}
	in := input{File: g.File, Node: "3:1", Edits: []edit{{Node: "3:2"}}}
	if _, err := c.resolveCopy(in); err != nil {
		t.Fatal(err)
	}
	in.Edits[0].Node = "2:1"
	if _, err := c.resolveCopy(in); err == nil {
		t.Fatal("source ID accepted")
	}
	in.Edits[0] = edit{Node: "3:2", Duplicate: true, Into: "2:1"}
	if _, err := c.resolveCopy(in); err == nil {
		t.Fatal("foreign destination accepted")
	}
	in.Edits[0] = edit{Node: "3:2"}
	t.Setenv("MULTICA_TASK_ID", "later")
	if _, err := c.resolveCopy(in); err == nil {
		t.Fatal("previous task can edit")
	}
}

func TestDraftRecoveryRequiresVerifiedReceipt(t *testing.T) {
	t.Setenv("MULTICA_TASK_ID", "resume")
	g := grant{File: "testFile", SourcePage: "1:2", Page: "1:2", SourceFrame: "2:3", SamePage: true, Issue: "00000000-0000-4000-8000-000000000123", Version: 10}
	r := copyReceipt{ID: "3:1", Grant: g, Name: "Design", Nodes: []string{"3:1", "3:2"}}
	r.Key = copyKey(g, input{File: g.File, Node: g.SourceFrame, Name: r.Name})
	c := Client{receiptPath: t.TempDir() + "/scope.receipt"}
	save := func() {
		data, err := json.Marshal(r)
		if err != nil || os.WriteFile(c.receiptPath, data, 0600) != nil {
			t.Fatal("write fixture")
		}
	}
	save()
	in := input{Node: r.ID, File: g.File, Edits: []edit{{Node: "3:2"}}}
	if _, err := c.resolveCopy(in); err != nil {
		t.Fatal(err)
	}
	in.Edits[0].Into = "2:3"
	if _, err := c.resolveCopy(in); err == nil {
		t.Fatal("original accepted")
	}
	in.Edits[0].Into = ""
	r.Grant.Version++
	save()
	if _, err := c.resolveCopy(in); err == nil {
		t.Fatal("changed binding accepted")
	}
}
