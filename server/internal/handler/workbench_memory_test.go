package handler

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func enableTestLibrary(t *testing.T, h *Handler, project string) {
	t.Helper()
	cfg := h.Workbench
	product := cfg.products[parseUUID(project)]
	folder, err := h.Queries.CreateDocFolder(t.Context(), db.CreateDocFolderParams{WorkspaceID: cfg.workspace, Title: "Library " + project, Visibility: "private", OwnerID: cfg.owner, CreatedByType: "member", CreatedByID: cfg.owner})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM doc_folder WHERE id=$1", folder.ID) })
	doc, err := h.Queries.CreateDoc(t.Context(), db.CreateDocParams{WorkspaceID: cfg.workspace, FolderID: folder.ID, Title: "Decisions", Content: "Resource snapshot\nPublic format\nRestricted resource", Visibility: "private", OwnerID: cfg.owner, AuthorType: "member", AuthorID: cfg.owner})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM doc WHERE id=$1", doc.ID) })
	entry := func(id, scope, school, quote string) productReference {
		return productReference{Code: id, Title: "Resource", Document: uuidToString(doc.ID), Edition: scope, School: school, Status: "reference", Version: "v1", Source: "Design review", Excerpt: quote}
	}
	book := productLibrary{Project: product.Project, Lead: product.Lead, Folder: folder.ID, Home: doc.ID, Entries: []productReference{
		entry("G", "general", "", "Resource snapshot"), entry("S", "standard", "", "Public format"), entry("N", "school", "North", "Restricted resource"), entry("X", "general", "", "Retired wording"),
	}}
	product.LibraryPath = filepath.Join(t.TempDir(), "library.json")
	raw, err := json.Marshal(book)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(product.LibraryPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	product.library = loadProductLibrary(product)
	if product.library == nil || loadProductLibrary(workbenchProduct{LibraryPath: product.LibraryPath, Lead: product.Lead, Project: cfg.workspace}) != nil {
		t.Fatal("missing project binding")
	}
	cfg.products[product.Project] = product
}

func TestWorkbenchProductMemory(t *testing.T) {
	seedTestCatalog(t)
	runtimeID := dbfx.Runtime(t, "Product test")
	pm := dbfx.Agent(t, "Product lead", runtimeID)
	director := dbfx.Agent(t, "Coordinator", runtimeID)
	project := dbfx.Project(t, "Library product", testutil.Cols{"visibility": "private", "lead_type": "agent", "lead_id": pm})
	addProjectMemberRow(t, project, testUserID)
	flow := createTestWorkflowSteps(t, "Library workflow", []map[string]any{{"status_key": "backlog"}, {"status_key": "in_progress"}, {"status_key": "in_review"}})
	setProjectWorkflow(t, project, map[string]any{"workflow_id": flow.ID}).Want(200)
	setWorkflowHandoff(t, flow.ID, "in_progress", map[string]any{"handler": map[string]any{"type": "agent", "id": pm}, "instructions": "Handle the request", "next_status_key": "in_review"}).Want(200)
	setWorkflowHandoff(t, flow.ID, "in_review", map[string]any{"handler": map[string]any{"type": "member", "id": testUserID}, "instructions": "Check results"}).Want(200)
	h := useWorkbenchForTest(t, testWorkspaceID, testWorkspaceID)
	cfg := h.Workbench
	cfg.routes, cfg.organization, cfg.director = nil, "org", parseUUID(director)
	key := parseUUID(project)
	cfg.products = map[pgtype.UUID]workbenchProduct{key: {Project: key, Lead: parseUUID(pm)}}
	enableTestLibrary(t, h, project)
	const path = "/api/workbench/memory"
	testutil.Call(t, h.WorkbenchMemory, workbenchRequest(t, path, nil)).Want(403)
	var current, run string
	start := func(name string) {
		t.Helper()
		input := workbenchIntakeRequest{Organization: "org", Space: "test", Name: "Source", Item: name, Updated: 101, Title: "Resource audit", Project: project, Dispatch: true}
		var issue IssueResponse
		testutil.Call(t, h.WorkbenchIntake, workbenchRequest(t, "/api/workbench/intake", input)).Want(201).JSON(&issue)
		cleanupAutopilotChildIssue(t, issue.ID)
		claim, raw := claimTaskByRuntimeForTest(t, runtimeID)
		var payload struct {
			Task AgentTaskResponse `json:"task"`
		}
		if claim == nil || json.Unmarshal([]byte(raw), &payload) != nil || payload.Task.IssueID != issue.ID || !payload.Task.WorkbenchMemory {
			t.Fatal("claim did not request a fresh lookup")
		}
		current, run = issue.ID, claim.ID
		req := newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+run+"/start", nil)
		testutil.Call(t, h.StartTask, withURLParam(req, "taskId", run)).Want(200)
	}
	request := func(body any) *http.Request {
		req := workbenchRequest(t, path+"?query=resource&school=North", body)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Task-ID", run)
		req.Header.Set("X-Agent-ID", pm)
		return req
	}
	revision := func() int64 { return int64(readWorkbenchCard(t, h, current)["revision"].(float64)) }
	scope := func(edition, school string) {
		t.Helper()
		req := productDecisionRequest{ID: current, Version: 101, Revision: revision(), Edition: edition, School: school, Reason: "Resource coverage"}
		testutil.Call(t, h.SetWorkbenchScope, request(req)).Want(200)
	}
	check := func(want string, prior int) {
		t.Helper()
		var got struct {
			References []productReference
			Prior      []productReference `json:"prior_work"`
			Recheck    []string           `json:"recheck_codes"`
		}
		testutil.Call(t, h.WorkbenchMemory, request(nil)).Want(200).JSON(&got)
		codes := ""
		for _, ref := range got.References {
			codes += ref.Code
		}
		if codes != want || len(got.Prior) != prior || len(got.Recheck) != 1 || got.Recheck[0] != "X" {
			t.Fatalf("scope mismatch: %s %#v", codes, got)
		}
		if prior > 0 && (got.Prior[0].Status != "suggestion" || got.Prior[0].Excerpt != "Resource v2" || got.Prior[0].Pending != "Check fallback" || got.Prior[0].Source != "org/first") {
			t.Fatalf("incorrect attribution: %#v", got.Prior)
		}
	}
	start("first")
	check("G", 0)
	scope("school", "North")
	check("GN", 0)
	in := lessonRequest{Version: 101, Revision: revision(), Lesson: "Resource v1"}
	testutil.Call(t, h.RecordWorkbenchLesson, request(in)).Want(200)
	testutil.Call(t, h.RecordWorkbenchLesson, request(in)).Want(200)
	if revision() != in.Revision+1 {
		t.Fatal("duplicate note")
	}
	in.Lesson, in.Pending = "Resource v2", "Check fallback"
	testutil.Call(t, h.RecordWorkbenchLesson, request(in)).Want(409)
	in.Revision = revision()
	testutil.Call(t, h.RecordWorkbenchLesson, request(in)).Want(200)
	note, ok := readWorkbenchCard(t, h, current)["product_note"].(map[string]any)
	if !ok || note["lesson"] != in.Lesson || note["pending"] != in.Pending {
		t.Fatal("owner cannot inspect the latest suggestion")
	}
	testutil.Call(t, h.RecordWorkbenchLesson, request(map[string]any{"status": "confirmed"})).Want(400)
	first := current
	agentUpdateIssue(t, current, pm, run, map[string]any{"status": "in_review"}).Want(200)
	testutil.Call(t, h.RecordWorkbenchLesson, request(in)).Want(403)
	if completeTaskViaHandler(t, run, "Ready").Code != 200 {
		t.Fatal("finish first run")
	}
	start("second")
	check("G", 0)
	scope("standard", "")
	check("GS", 0)
	scope("school", "South")
	check("G", 0)
	scope("school", "North")
	check("GN", 1)
	dbfx.Exec(t, "UPDATE issue SET status='in_progress' WHERE id=$1", first)
	check("GN", 0)
	dbfx.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", first)
	check("GN", 1)
	dbfx.Exec(t, `UPDATE issue SET metadata=metadata||'{"workbench.observed":102}'::jsonb WHERE id=$1`, first)
	check("GN", 0)
	dbfx.Exec(t, `UPDATE issue SET metadata=metadata||'{"workbench.observed":102}'::jsonb WHERE id=$1`, current)
	testutil.Call(t, h.WorkbenchMemory, request(nil)).Want(403)
	testutil.Call(t, h.RecordWorkbenchLesson, request(in)).Want(403)
	if completeTaskViaHandler(t, run, "Checked").Code != 200 {
		t.Fatal("finish second run")
	}
}
