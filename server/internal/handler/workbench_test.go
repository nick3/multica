package handler

import (
	"encoding/json"
	"github.com/jackc/pgx/v5/pgtype"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

func TestWorkbenchOwnerOnly(t *testing.T) {
	t.Setenv("FF_PERSONAL_WORKBENCH", "true")
	cfg := &PersonalWorkbench{workspace: parseUUID(testWorkspaceID), owner: parseUUID(testUserID), origin: "https://example.test"}
	h := &Handler{Workbench: cfg, FeatureFlags: featureflag.NewService(featureflag.NewEnvProvider("FF_"))}
	member := db.Member{WorkspaceID: cfg.workspace, UserID: cfg.owner, Role: "owner"}
	req := httptest.NewRequest(http.MethodGet, "/api/workbench/board", nil)
	req.Header.Set("X-User-ID", testUserID)
	req = req.WithContext(middleware.SetMemberContext(t.Context(), testWorkspaceID, member))
	if !h.hasWorkbenchAccess(req) {
		t.Fatal("owner denied")
	}
	for _, source := range []string{"task_token", "mcp", "unknown"} {
		machine := req.Clone(req.Context())
		machine.Header.Set("X-Actor-Source", source)
		if h.hasWorkbenchAccess(machine) {
			t.Errorf("allowed %q", source)
		}
	}
	other := req.Clone(req.Context())
	other.Header.Set("X-User-ID", testWorkspaceID)
	pat := req.WithContext(middleware.WithPersonalAccessToken(req.Context(), middleware.PATAuth{UserID: testUserID}))
	wrongWorkspace := req.WithContext(middleware.SetMemberContext(req.Context(), testUserID, member))
	if h.hasWorkbenchAccess(other) || h.hasWorkbenchAccess(pat) || h.hasWorkbenchAccess(wrongWorkspace) {
		t.Error("access escaped owner or workspace")
	}
	post := httptest.NewRequest(http.MethodPost, "/api/workbench/acknowledge", strings.NewReader(`{}`)).WithContext(req.Context())
	post.Header.Set("X-User-ID", testUserID)
	post.Header.Set("Content-Type", "application/json")
	post.Header.Set("X-Workbench-Request", "1")
	post.AddCookie(&http.Cookie{Name: auth.AuthCookieName, Value: "session"})
	post.Header.Set("Origin", "https://other.example.test")
	rec := httptest.NewRecorder()
	h.AcknowledgeWorkbenchSource(rec, post)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("foreign origin: %d", rec.Code)
	}
	post.Header.Set("Origin", cfg.origin)
	post.Header.Set("Authorization", "Bearer cli")
	rec = httptest.NewRecorder()
	h.AcknowledgeWorkbenchSource(rec, post)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bearer auth must not submit decisions: %d", rec.Code)
	}
	t.Setenv("FF_PERSONAL_WORKBENCH", "false")
	if h.hasWorkbenchAccess(req) {
		t.Error("disabled flag still grants access")
	}
}

func useWorkbenchForTest(t *testing.T, project, pilot string) *Handler {
	t.Helper()
	t.Setenv("FF_PERSONAL_WORKBENCH", "true")
	h := testHandler
	oldCfg, oldFlags := h.Workbench, h.FeatureFlags
	t.Cleanup(func() { h.Workbench, h.FeatureFlags = oldCfg, oldFlags })
	h.Workbench = &PersonalWorkbench{workspace: parseUUID(testWorkspaceID), owner: parseUUID(testUserID), origin: "https://example.test", pilot: parseUUID(pilot), routes: map[string]workbenchRoute{
		"org/test":   {Project: parseUUID(project), Dispatch: true},
		"other/test": {Project: parseUUID(project)},
	}}
	h.FeatureFlags = featureflag.NewService(featureflag.NewEnvProvider("FF_"))
	return h
}

func workbenchRequest(t *testing.T, path string, body any) *http.Request {
	t.Helper()
	req := newRequest("POST", path, body)
	member := db.Member{WorkspaceID: parseUUID(testWorkspaceID), UserID: parseUUID(testUserID), Role: "owner"}
	req = req.WithContext(middleware.SetMemberContext(t.Context(), testWorkspaceID, member))
	req.Header.Set("Origin", "https://example.test")
	req.Header.Set("X-Workbench-Request", "1")
	req.AddCookie(&http.Cookie{Name: auth.AuthCookieName, Value: "session"})
	return req
}

func readWorkbenchCard(t *testing.T, h *Handler, id string) map[string]any {
	t.Helper()
	req := workbenchRequest(t, "/api/workbench/board", nil)
	req.Method = "GET"
	var data struct {
		Cards []map[string]any `json:"cards"`
	}
	testutil.Call(t, h.WorkbenchBoard, req).Want(200).JSON(&data)
	for _, card := range data.Cards {
		if card["id"] == id {
			return card
		}
	}
	return nil
}

func TestWorkbenchSourceVersion(t *testing.T) {
	seedTestCatalog(t)
	proj := dbfx.Project(t, "Visible", testutil.Cols{"visibility": "private"})
	addProjectMemberRow(t, proj, testUserID)
	h := useWorkbenchForTest(t, proj, testWorkspaceID)
	in := workbenchIntakeRequest{Organization: "org", Space: "test", Item: "stable", Project: proj, Title: "Request", Updated: 100}
	submit := func(in workbenchIntakeRequest, status int) IssueResponse {
		t.Helper()
		req := workbenchRequest(t, "/api/workbench/intake", in)
		var result IssueResponse
		res := testutil.Call(t, h.WorkbenchIntake, req).Want(status)
		if status < 300 {
			res.JSON(&result)
		}
		return result
	}
	first := submit(in, 201)
	cleanupAutopilotChildIssue(t, first.ID)
	if first.Status != "backlog" || first.AssigneeID != nil {
		t.Fatal("inbox started work")
	}
	in.Title = "Renamed"
	in.Dispatch = true
	in.Updated = 200
	second := submit(in, 200)
	if second.ID != first.ID || second.Status != "backlog" || second.Title != first.Title {
		t.Fatal("replacement overwrote a card")
	}
	acknowledge := func(id string, revision, version int64, want int) {
		t.Helper()
		req := workbenchRequest(t, "/api/workbench/acknowledge", map[string]any{"id": id, "revision": revision, "version": version})
		testutil.Call(t, h.AcknowledgeWorkbenchSource, req).Want(want)
	}
	in.Updated = 201
	third := submit(in, 200)
	acknowledge(first.ID, second.Revision, 200, 409)
	in.Updated = 199
	if retry := submit(in, 200); retry.Revision != third.Revision {
		t.Fatal("out-of-order delivery changed a newer version")
	}
	desktopAck := workbenchRequest(t, "/api/workbench/acknowledge", map[string]any{"id": first.ID, "revision": third.Revision, "version": 201})
	signDesktopFixture(t, h, desktopAck)
	testutil.Call(t, h.VerifyWorkbenchDesktop(http.HandlerFunc(h.AcknowledgeWorkbenchSource)).ServeHTTP, desktopAck).Want(200)
	acknowledge(first.ID, third.Revision, 201, 409)
	card := readWorkbenchCard(t, h, first.ID)
	if card["version"] != float64(201) || card["observed"] != float64(201) || card["status"] != "backlog" {
		t.Fatalf("acknowledgement: %v", card)
	}
	in.Dispatch, in.Updated, in.Availability = false, 201, "missing"
	missing := submit(in, 200)
	if retry := submit(in, 200); retry.Revision != missing.Revision || retry.Status != "backlog" {
		t.Fatal("repeated absence updated or closed a card")
	}
	setPage := func(revision int64, want int) {
		req := workbenchRequest(t, "/api/workbench/draft", map[string]any{"id": first.ID, "revision": revision, "link": "https://www.figma.com/design/exampleFile/?node-id=1-2"})
		testutil.Call(t, h.SetWorkbenchDraft, req).Want(want)
	}
	setPage(missing.Revision, 409)
	in.Availability, in.Updated = "open", 200
	submit(in, 200)
	if readWorkbenchCard(t, h, first.ID)["availability"] != "missing" {
		t.Fatal("stale recovery released a hold")
	}
	in.Updated = 201
	open := submit(in, 200)
	setPage(open.Revision, 200)
	in.Availability, in.Updated = "closed", 202
	closed := submit(in, 200)
	if closed.Status != "backlog" || readWorkbenchCard(t, h, first.ID)["availability"] != "closed" {
		t.Fatal("closed upstream must await local review")
	}
	setPage(closed.Revision, 409)
	in.Availability, in.Dispatch = "", true
	in.Organization = "outside"
	submit(in, 403)
	in.Organization = "other"
	submit(in, 403)
	in.Dispatch = false
	other := submit(in, 201)
	cleanupAutopilotChildIssue(t, other.ID)
	if first.ID == other.ID {
		t.Fatal("cross-organization collision")
	}
	hidden := dbfx.Project(t, "Hidden", testutil.Cols{"visibility": "private"})
	dbfx.Exec(t, `UPDATE issue SET project_id=$1 WHERE id=$2`, hidden, other.ID)
	if readWorkbenchCard(t, h, other.ID) != nil {
		t.Fatal("private project leaked")
	}
	submit(in, 409)
}

func TestWorkbenchBindExistingIssue(t *testing.T) {
	seedTestCatalog(t)
	project := dbfx.Project(t, "Private", testutil.Cols{"visibility": "private"})
	addProjectMemberRow(t, project, testUserID)
	h := useWorkbenchForTest(t, project, testWorkspaceID)
	id := uuidToString(h.Workbench.issueID("org/existing"))
	dbfx.Issue(t, "Original", testutil.Cols{"id": id, "status": "in_review", "project_id": project, "metadata": `{"review_question":"Which version?"}`})
	in := workbenchIntakeRequest{Organization: "org", Space: "test", Item: "existing", Project: project, Title: "Ignored", Updated: 101, Dispatch: true}
	var issue IssueResponse
	for range 2 {
		testutil.Call(t, h.WorkbenchIntake, workbenchRequest(t, "/api/workbench/intake", in)).Want(200).JSON(&issue)
		if issue.ID != id || issue.AssigneeID != nil || issue.Status != "in_review" || issue.Title != "Original" {
			t.Fatal("binding changed an existing issue")
		}
	}
	card := readWorkbenchCard(t, h, id)
	if card["question"] != "Which version?" || card["source"] != "org/existing" || card["version"] != float64(101) || len(card["source_hash"].(string)) != 64 {
		t.Fatal("missing original question or source URL")
	}
	for _, key := range []string{scopeKey, sourceName, sourceKey, sourceSpace, sourceObserved, sourceVersion, sourceAvailability, draftKey, draftPolicyKey} {
		req := workbenchRequest(t, "/api/issues/"+id+"/metadata/"+key, map[string]any{"value": "replaced"})
		req = withURLParam(withURLParam(req, "id", id), "key", key)
		testutil.Call(t, h.SetIssueMetadataKey, req).Want(403)
		testutil.Call(t, h.DeleteIssueMetadataKey, req).Want(403)
	}
}

// This probe substitutes deterministic actor actions for the LLM. PostgreSQL,
// dispatch, claim, role bindings, private project, updates and wakeups are real.
func TestWorkbenchAutomationHandoffs(t *testing.T) {
	seedTestCatalog(t)
	runtimeID := dbfx.Runtime(t, "test daemon")
	director := dbfx.Agent(t, "dispatch", runtimeID)
	pm := dbfx.Agent(t, "product manager", runtimeID)
	ux := dbfx.Agent(t, "designer", runtimeID)
	wsServer := createWorkspaceMcpServerForTest(t, "yunxiao_read", `{"url":"https://intake.invalid/mcp"}`)
	addAgentMcpServerForTest(t, director, wsServer)
	pilotID := createWebhookTestAutopilot(t, director, "active", "run_only")
	trigger := dbfx.Insert(t, "autopilot_trigger", testutil.Cols{
		"autopilot_id": pilotID, "kind": "schedule", "enabled": true,
		"created_by_type": "member", "created_by_id": testUserID,
		"published_by_type": "member", "published_by_id": testUserID,
		"cron_expression": "*/15 9-18 * * 1-5", "timezone": "Asia/Shanghai",
	})
	pilot, err := testHandler.Queries.GetAutopilot(t.Context(), parseUUID(pilotID))
	if err != nil {
		t.Fatal(err)
	}
	instant := time.Now().UTC().Truncate(time.Minute)
	run, err := testHandler.AutopilotService.DispatchAutopilotForPlan(t.Context(), pilot, parseUUID(trigger), "schedule", nil, instant)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := testHandler.AutopilotService.DispatchAutopilotForPlan(t.Context(), pilot, parseUUID(trigger), "schedule", nil, instant)
	if err == nil && (replay.ID != run.ID || replay.TaskID != run.TaskID) {
		t.Fatal("replay created extra dispatch")
	}
	t.Log("dispatch retry reused the run and the task")
	if err != nil {
		t.Fatal(err)
	}
	if run.IssueID.Valid || !run.TaskID.Valid {
		t.Fatalf("unexpected dispatch: %s", run.Status)
	}
	claim, body := claimTaskByRuntimeForTest(t, runtimeID)
	if claim == nil || claim.ID != uuidToString(run.TaskID) || !strings.Contains(body, "https://intake.invalid/mcp") {
		t.Fatal("unexpected run_only claim or missing mock binding")
	}
	t.Log("schedule dispatched a run without issue and included the bound mock MCP")
	begin := func(task string) {
		t.Helper()
		req := newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+task+"/start", nil)
		testutil.Call(t, testHandler.StartTask, withURLParam(req, "taskId", task)).Want(http.StatusOK)
	}
	begin(claim.ID)

	project := dbfx.Project(t, "Test Product", testutil.Cols{"visibility": "private", "lead_type": "agent", "lead_id": pm})
	addProjectMemberRow(t, project, testUserID)
	custom := func(name string) map[string]any {
		return map[string]any{"new_status": map[string]any{"name": name, "category": "started"}}
	}
	steps := []map[string]any{{"status_key": "backlog"}, {"status_key": "in_progress"}, custom("Design"), custom("Product review"), custom("Summary"), {"status_key": "in_review"}, {"status_key": "blocked"}}
	wf := createTestWorkflowSteps(t, "Product delivery", steps)
	setProjectWorkflow(t, project, map[string]any{"workflow_id": wf.ID}).Want(http.StatusOK)
	design, review, report := wf.Steps[3].StatusKey, wf.Steps[4].StatusKey, wf.Steps[5].StatusKey
	bind := func(key, kind, id, next, back string) {
		data := map[string]any{"handler": map[string]any{"type": kind, "id": id}, "instructions": "Process this step", "next_status_key": next, "back_status_key": back}
		setWorkflowHandoff(t, wf.ID, key, data).Want(http.StatusOK)
	}
	bind("in_progress", "agent", pm, report, "")
	bind(design, "agent", ux, review, "")
	bind(review, "agent", pm, "done", design)
	bind(report, "agent", director, "in_review", "todo")
	bind("in_review", "member", testUserID, "done", "in_progress")
	create := func(agentID, taskID, title, state, parent string) string {
		t.Helper()
		data := map[string]any{"title": title, "status": state}
		if parent == "" {
			data["project_id"] = project
		} else {
			data["parent_issue_id"] = parent
		}
		req := newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, data)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", agentID)
		req.Header.Set("X-Task-ID", taskID)
		var result IssueResponse
		testutil.Call(t, testHandler.CreateIssue, req).Want(http.StatusCreated).JSON(&result)
		cleanupAutopilotChildIssue(t, result.ID)
		return result.ID
	}
	start := func(issue, agent, state string) string {
		t.Helper()
		actual, kind, owner := issueStatusAndAssignee(t, issue)
		if actual != state || kind != "agent" || owner != agent {
			t.Fatalf("unexpected state=%s, kind=%s, intended assignee=%v", actual, kind, owner == agent)
		}
		var count int
		dbfx.QueryRow(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND status='queued'`, issue).Scan(&count)
		if count != 1 {
			t.Fatalf("queued %d instead of 1 for %s", count, state)
		}
		var task string
		dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND status='queued' AND originator_user_id=$3`, issue, agent, testUserID).Scan(&task)
		actualClaim, claimBody := claimTaskByRuntimeForTest(t, runtimeID)
		if actualClaim == nil || actualClaim.ID != task {
			t.Fatalf("missing or wrong claim for %s", state)
		}
		if strings.Contains(claimBody, "https://intake.invalid/mcp") != (agent == director) {
			t.Fatal("unexpected mock MCP access")
		}
		begin(task)
		t.Logf("%s: assignee and one queued task verified", state)
		return task
	}
	finish := func(task string) {
		t.Helper()
		result := completeTaskViaHandler(t, task, "Simulated output")
		if result.Code != 200 {
			t.Fatalf("completion failed: %d", result.Code)
		}
	}
	move := func(issue, agent, task, state string) {
		t.Helper()
		agentUpdateIssue(t, issue, agent, task, map[string]any{"status": state}).Want(http.StatusOK)
		finish(task)
	}
	h := useWorkbenchForTest(t, project, pilotID)
	h.Workbench.director = parseUUID(director)
	h.Workbench.organization = "org"
	h.Workbench.routes = nil
	h.Workbench.products = map[pgtype.UUID]workbenchProduct{parseUUID(project): {Project: parseUUID(project), Lead: parseUUID(pm), Hints: []string{"product"}, Designs: []workbenchDesign{
		{File: "exampleFile", Page: "2:1", Edition: "standard"},
		{File: "exampleFile", Page: "2:2", Edition: "school", School: "North"},
		{File: "exampleFile", Page: "2:3", Edition: "school", School: "South"},
		{File: "exampleFile", Page: "2:4", Edition: "school", School: "North"},
	}}}
	inbox := dbfx.Project(t, "Inbox", testutil.Cols{"visibility": "private"})
	addProjectMemberRow(t, inbox, testUserID)
	h.Workbench.inbox = parseUUID(inbox)
	intake := func(item, title, taskID string, want int) IssueResponse {
		t.Helper()
		req := workbenchRequest(t, "/api/workbench/intake", workbenchIntakeRequest{Organization: "org", Space: "new-source", Name: "North", Item: item, Title: title, Project: project, Updated: 100, Dispatch: true})
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", director)
		req.Header.Set("X-Task-ID", taskID)
		var issue IssueResponse
		res := testutil.Call(t, h.WorkbenchIntake, req).Want(want)
		if want < 300 {
			res.JSON(&issue)
		}
		return issue
	}
	intake("source-1", "Rejected", testUserID, 403)
	intake("source-1", "Inbox-only mode", claim.ID, 403)
	setDispatch := func(enabled bool) {
		t.Helper()
		req := workbenchRequest(t, "/api/workbench/dispatch", map[string]any{"autopilot_id": pilotID, "enabled": enabled})
		testutil.Call(t, h.SetWorkbenchDispatch, req).Want(200)
	}
	original, err := h.Queries.GetWorkspace(t.Context(), h.Workbench.workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := h.Queries.UpdateWorkspace(t.Context(), db.UpdateWorkspaceParams{ID: original.ID, Settings: original.Settings}); err != nil {
			t.Error(err)
		}
	}()
	checkSettings := func(in string, expected bool) {
		req := workbenchRequest(t, "/api/workspaces/"+testWorkspaceID, nil)
		if _, err := h.updateWorkspaceSettings(req, db.UpdateWorkspaceParams{ID: original.ID, Settings: []byte(in)}); err != nil || h.dispatchEnabled(req) != expected {
			t.Fatalf("ordinary settings changed dispatch: %v", err)
		}
	}
	checkSettings(`{"workbench_dispatch":"`+pilotID+`"}`, false)
	setDispatch(true)
	checkSettings(`{}`, true)
	defer setDispatch(false)
	register := func(items []workbenchCandidate, want int) {
		t.Helper()
		req := workbenchRequest(t, "/api/workbench/candidates", items)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", director)
		req.Header.Set("X-Task-ID", claim.ID)
		testutil.Call(t, h.SetWorkbenchCandidates, req).Want(want)
	}
	items := []workbenchCandidate{{Source: "new-source/source-1", Name: "North", Version: 100}, {Source: "new-source/source-2", Name: "North", Version: 100}}
	intake("source-1", "No candidate set", claim.ID, 403)
	register(items, 200)
	register(items, 200)
	register(append(items, workbenchCandidate{Source: "new-source/other", Name: "North", Version: 100}), 409)
	intake("other", "Unlisted assignment", claim.ID, 403)
	root := intake("source-1", "Simulated product request", claim.ID, 201).ID
	cleanupAutopilotChildIssue(t, root)
	if replay := intake("source-1", "New title", claim.ID, 200); replay.ID != root {
		t.Fatal("duplicate dispatch")
	}
	plain := intake("source-2", "Simulated product request", claim.ID, 201).ID
	cleanupAutopilotChildIssue(t, plain)
	planReq := workbenchRequest(t, "/api/workbench/intake", nil)
	planReq.Method = "GET"
	planReq.Header.Set("X-Actor-Source", "task_token")
	planReq.Header.Set("X-Agent-ID", director)
	planReq.Header.Set("X-Task-ID", claim.ID)
	var scan struct {
		Dispatch bool                `json:"auto_dispatch"`
		Known    map[string]int64    `json:"known"`
		Products map[string][]string `json:"products"`
	}
	testutil.Call(t, h.WorkbenchIntakePlan, planReq).Want(200).JSON(&scan)
	if !scan.Dispatch || scan.Known["org/source-1"] != 100 || len(scan.Products[project]) != 1 {
		t.Fatal("incorrect intake plan")
	}
	finish(claim.ID)
	testutil.Call(t, h.WorkbenchIntakePlan, planReq).Want(403)
	intake("source-3", "Rejected", claim.ID, 403)
	initial := start(root, pm, "in_progress")
	requestAsPM := func(path string, data map[string]any) *http.Request {
		req := newRequest("POST", path, data)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", pm)
		req.Header.Set("X-Task-ID", initial)
		return req
	}
	batch := requestAsPM("/api/issues/batch-update", map[string]any{"issue_ids": []string{root}, "updates": map[string]any{"status": "done"}})
	var skipped batchUpdateTestResponse
	testutil.Call(t, h.BatchUpdateIssues, batch).Want(200).JSON(&skipped)
	if skipped.Updated != 0 || resultFor(t, skipped, root).Code != "workflow_rejected" {
		t.Fatal("batch accepted an agent's terminal move")
	}
	moveReq := requestAsPM("/api/issues/"+root+"/move", map[string]any{"status": "done", "before_id": nil, "after_id": nil})
	testutil.Call(t, h.MoveIssue, withURLParam(moveReq, "id", root)).Want(http.StatusConflict)
	agentUpdateIssue(t, root, pm, initial, map[string]any{"status": "done"}).Want(http.StatusConflict)
	agentUpdateIssue(t, root, pm, initial, map[string]any{"status": "in_review"}).Want(http.StatusConflict)
	ask := postAgentComment(t, root, pm, initial, map[string]any{"content": "[@Owner](mention://member/" + testUserID + ") Which scenario?"})
	finish(initial)
	if pendingTaskCountForAgentIssue(t, root, pm) != 0 {
		t.Fatal("question restarted PM prematurely")
	}
	if card := readWorkbenchCard(t, h, root); card["question_id"] != ask.ID {
		t.Fatalf("question not surfaced: %v", card)
	}
	postCommentForTriggerPreviewTest(t, root, map[string]any{"content": "Simulated scope information", "parent_id": ask.ID})
	if card := readWorkbenchCard(t, h, root); card["question_id"] != nil {
		t.Error("answered question still open")
	}
	scopeCall := func(task, agent string, input productDecisionRequest, code int) {
		t.Helper()
		req := workbenchRequest(t, "/api/workbench/scope", input)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", agent)
		req.Header.Set("X-Task-ID", task)
		testutil.Call(t, h.SetWorkbenchScope, req).Want(code)
	}
	checkSource := func(task, agent string, want int) {
		t.Helper()
		req := workbenchRequest(t, "/api/workbench/assignment", nil)
		req.Method = "GET"
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", agent)
		req.Header.Set("X-Task-ID", task)
		res := testutil.Call(t, h.WorkbenchAssignment, req).Want(want)
		if want == 200 {
			var data struct{ Space, Item string }
			res.JSON(&data)
			if data.Space != "new-source" || data.Item != "source-1" {
				t.Fatal("wrong source")
			}
		}
	}
	currentRevision := func(id string) int64 { return int64(readWorkbenchCard(t, h, id)["revision"].(float64)) }
	shared := start(plain, pm, "in_progress")
	agentUpdateIssue(t, plain, pm, shared, map[string]any{"status": report}).Want(409)
	standard := productDecisionRequest{ID: plain, Version: 100, Revision: currentRevision(plain), Edition: "standard", Reason: "Reusable filtering for all customers"}
	const fig = "https://www.figma.com/design/exampleFile/?node-id="
	checkGrant := func(id, want string) {
		t.Helper()
		row, err := h.Queries.GetIssueInWorkspace(t.Context(), db.GetIssueInWorkspaceParams{ID: parseUUID(id), WorkspaceID: h.Workbench.workspace})
		if err != nil {
			t.Fatal(err)
		}
		got, _ := parseIssueMetadata(row.Metadata)[draftKey].(string)
		if got != want {
			t.Errorf("expected grant %q, got %q", want, got)
		}
	}
	standard.Page, standard.Frame = fig+"2-1", fig+"3-5"
	scopeCall(shared, pm, standard, 200)
	checkGrant(plain, "")
	h.Workbench.autoCopy = registeredCopy
	standard.Page = fig + "8-1"
	standard.Revision = currentRevision(plain)
	scopeCall(shared, pm, standard, 200)
	checkGrant(plain, "")
	h.Workbench.autoCopy = scopedCopy
	standard.Revision = currentRevision(plain)
	scopeCall(shared, pm, standard, 200)
	checkGrant(plain, "100/exampleFile/8:1/copy/3:5")
	standard.Page = fig + "8-2"
	standard.Revision = currentRevision(plain)
	scopeCall(shared, pm, standard, 200)
	checkGrant(plain, "100/exampleFile/8:2/copy/3:5")
	standard.Page = fig + "2-1"
	standard.Revision = currentRevision(plain)
	scopeCall(shared, pm, standard, 200)
	scopeCall(shared, pm, standard, 200)
	checkGrant(plain, "100/exampleFile/2:1/copy/3:5")
	testutil.Call(t, h.SetWorkbenchDraft, workbenchRequest(t, "/api/workbench/draft", map[string]any{
		"id": plain, "revision": currentRevision(plain), "link": "",
	})).Want(200)
	standard.Revision = currentRevision(plain)
	standard.Page = fig + "8-2"
	standard.Reason = "Changed page after revocation"
	scopeCall(shared, pm, standard, 200)
	checkGrant(plain, "")
	standard.Page, standard.Frame = "", ""
	standard.Revision = currentRevision(plain)
	scopeCall(shared, pm, standard, 200)
	scopeCall(shared, pm, standard, 200)
	move(plain, pm, shared, report)
	plan := start(root, pm, "in_progress")
	checkSource(plan, pm, 200)
	checkSource(plan, ux, 403)
	decision := productDecisionRequest{ID: root, Version: 99, Revision: currentRevision(root), Edition: "school", School: "North", Reason: "Local review process", Page: fig + "2-2", Frame: fig + "3-4"}
	scopeCall(plan, pm, decision, 409)
	decision.Version = 100
	scopeCall(plan, ux, decision, 403)
	decision.School = ""
	scopeCall(plan, pm, decision, 400)
	decision.School = "South"
	scopeCall(plan, pm, decision, 409)
	decision.Page = fig + "2-3"
	scopeCall(plan, pm, decision, 409)
	decision.School = "North"
	decision.Page = fig + "2-1"
	scopeCall(plan, pm, decision, 409)
	decision.Page = fig + "2-2"
	scopeCall(plan, pm, decision, 200)
	checkGrant(root, "100/exampleFile/2:2/copy/3:4")
	registered, err := h.Queries.GetIssueInWorkspace(t.Context(), db.GetIssueInWorkspaceParams{ID: parseUUID(root), WorkspaceID: h.Workbench.workspace})
	if err != nil {
		t.Fatal(err)
	}
	verifyAuto := func(observed int64, want bool) {
		t.Helper()
		_, _, _, ok := h.Workbench.authorizedDesign(registered, sourceState{Key: "org/source-1", Version: 100, Observed: observed})
		if ok != want {
			t.Fatalf("automatic grant valid = %v, want %v", ok, want)
		}
	}
	verifyAuto(100, true)
	verifyAuto(101, false)
	h.Workbench.autoCopy = ""
	verifyAuto(100, false)
	h.Workbench.autoCopy = registeredCopy
	pages := h.Workbench.products[parseUUID(project)].Designs
	pages[1].School = "Other"
	verifyAuto(100, false)
	pages[1].School = "North"
	verifyAuto(100, true)
	scope, ok := readWorkbenchCard(t, h, root)["product_scope"].(string)
	var stored productScope
	if !ok || json.Unmarshal([]byte(scope), &stored) != nil || stored.School != "North" || stored.Frame != "3:4" {
		t.Fatal("missing scope")
	}
	agentUpdateIssue(t, root, pm, plan, map[string]any{"status": report}).Want(409)
	child := create(pm, plan, "Simulated design", design, root)
	if readWorkbenchCard(t, h, child)["waiting_draft"] != false {
		t.Error("registered design still waits for a grant")
	}
	if readWorkbenchCard(t, h, child)["product_scope"] != scope {
		t.Fatal("design lost the selected edition")
	}
	decision.Revision = currentRevision(root)
	decision.Reason = "Revised"
	scopeCall(plan, pm, decision, 409)
	delegate := func(state string, want int) {
		req := newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, map[string]any{"parent_issue_id": root, "title": "Retry", "status": state})
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", pm)
		req.Header.Set("X-Task-ID", plan)
		res := testutil.Call(t, h.CreateIssue, req).Want(want)
		if want == 200 {
			var issue IssueResponse
			res.JSON(&issue)
			if issue.ID != child {
				t.Fatal("retry duplicated design")
			}
		}
	}
	delegate(design, 200)
	grant := workbenchRequest(t, "/api/workbench/draft", map[string]any{
		"id": root, "revision": readWorkbenchCard(t, h, root)["revision"],
		"scope": scope, "link": "https://www.figma.com/design/exampleFile/Draft?node-id=1-2",
	})
	testutil.Call(t, h.SetWorkbenchDraft, grant).Want(200)
	delegate(design, 200)
	revoke := workbenchRequest(t, "/api/workbench/draft", map[string]any{
		"id": root, "revision": readWorkbenchCard(t, h, root)["revision"], "link": "",
	})
	testutil.Call(t, h.SetWorkbenchDraft, revoke).Want(200)
	delegate("done", 409)
	delegate(review, 409)
	agentUpdateIssue(t, root, pm, plan, map[string]any{"status": report}).Want(http.StatusConflict)
	finish(plan)
	delegate(design, 403)
	move(plain, director, start(plain, director, report), "in_review")
	if plainState, plainKind, plainOwner := issueStatusAndAssignee(t, plain); plainState != "in_review" || plainKind != "member" || plainOwner != testUserID {
		t.Fatal("plain branch needs human review")
	}
	t.Log("non-UI work bypassed design and reached owner")
	if card := readWorkbenchCard(t, h, child); card["parent_id"] != root {
		t.Fatal("child lost its parent")
	}
	firstDesign := start(child, ux, design)
	checkDraft := func(task, agent string, want int) {
		t.Helper()
		req := workbenchRequest(t, "/api/workbench/draft", nil)
		req.Method = "GET"
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", agent)
		req.Header.Set("X-Task-ID", task)
		res := testutil.Call(t, h.WorkbenchDraft, req).Want(want)
		if want == 200 {
			var data struct{ Issue, File, Page string }
			res.JSON(&data)
			if data.Issue != child || data.File != "exampleFile" || data.Page != "1:2" {
				t.Fatal("draft grant lost its source or destination")
			}
		}
	}
	checkDraft(firstDesign, ux, 403)
	agentUpdateIssue(t, child, ux, firstDesign, map[string]any{"status": review}).Want(409)
	setPage := func(link string, revision int64, want int) {
		t.Helper()
		req := workbenchRequest(t, "/api/workbench/draft", map[string]any{"id": root, "revision": revision, "link": link, "scope": scope})
		testutil.Call(t, h.SetWorkbenchDraft, req).Want(want)
	}
	readRevision := func() int64 { return int64(readWorkbenchCard(t, h, root)["revision"].(float64)) }
	rev := readRevision()
	setPage("https://example.test/design/exampleFile/?node-id=1-2", rev, 400)
	setPage("https://www.figma.com/design/wrongFile/?node-id=1-2", rev, 409)
	setPage(fig+"2-1", rev, 409)
	setPage(fig+"2-2", rev, 409)
	setPage(fig+"2-3", rev, 409)
	setPage(fig+"2-4", rev, 409)
	samePage := func(link string, want int) {
		req := workbenchRequest(t, "/api/workbench/draft", map[string]any{"id": root, "revision": readRevision(), "scope": scope, "link": link, "same_page": true})
		testutil.Call(t, h.SetWorkbenchDraft, req).Want(want)
	}
	samePage(fig+"2-1", 409)
	samePage(fig+"3-4", 409)
	finish(firstDesign)
	samePage(fig+"2-2", 200)
	samePage(fig+"2-2", 200)
	firstDesign = start(child, ux, design)
	reqSame := workbenchRequest(t, "/api/workbench/draft", nil)
	reqSame.Method = "GET"
	reqSame.Header.Set("X-Actor-Source", "task_token")
	reqSame.Header.Set("X-Agent-ID", ux)
	reqSame.Header.Set("X-Task-ID", firstDesign)
	var same struct {
		Same             bool   `json:"same_page"`
		Frame            string `json:"source_frame"`
		Page, Identifier string
	}
	testutil.Call(t, h.WorkbenchDraft, reqSame).Want(200).JSON(&same)
	if !same.Same || same.Page != "2:2" || same.Frame != "3:4" || same.Identifier == "" {
		t.Fatal("same-page grant lost the original frame")
	}
	setPage("", readRevision(), 200)
	checkDraft(firstDesign, ux, 403)
	rev = readRevision()
	setPage("https://www.figma.com/design/exampleFile/Draft?node-id=1-2&t=discard", rev, 200)
	setPage("", rev, 409)
	checkDraft(firstDesign, ux, 200)
	checkSource(firstDesign, ux, 403)
	checkDraft(firstDesign, pm, 403)
	setPage("", readRevision(), 200)
	checkDraft(firstDesign, ux, 403)
	samePage(fig+"2-2", 200)
	move(child, ux, firstDesign, review)
	checkDraft(firstDesign, ux, 403)
	firstReview := start(child, pm, review)
	checkDraft(firstReview, pm, 403)
	checkSource(firstReview, pm, 200)
	move(child, pm, firstReview, design)
	move(child, ux, start(child, ux, design), review)
	move(child, pm, start(child, pm, review), "done")
	move(root, pm, start(root, pm, "in_progress"), report)
	move(root, director, start(root, director, report), "in_review")
	state, kind, owner := issueStatusAndAssignee(t, root)
	if state != "in_review" || kind != "member" || owner != testUserID {
		t.Fatal("did not return to human")
	}
	t.Log("human review reached after one rejection and one child acceptance")

	// The HTTP test handler has no production activity listener.
	record := func(details string) {
		dbfx.Insert(t, "activity_log", testutil.Cols{"workspace_id": testWorkspaceID, "issue_id": root, "actor_type": "agent", "actor_id": director, "action": "status_changed", "details": details})
	}
	record(`{"from":"summary","to":"in_review"}`)
	feedback := func(agent string) string {
		t.Helper()
		postCommentForTriggerPreviewTest(t, root, map[string]any{"content": "[@Agent](mention://agent/" + agent + ") Please revise the layout."})
		task, _ := claimTaskByRuntimeForTest(t, runtimeID)
		if task == nil {
			t.Fatal("expected a comment run")
		}
		begin(task.ID)
		return task.ID
	}
	back := map[string]any{"status": "in_progress"}
	designerReply := feedback(ux)
	agentUpdateIssue(t, root, ux, designerReply, back).Want(409)
	finish(designerReply)
	stale := feedback(pm)
	record(`{"from":"summary","to":"in_review"}`)
	agentUpdateIssue(t, root, pm, stale, back).Want(409)
	finish(stale)
	reply := feedback(director)
	agentUpdateIssue(t, root, director, reply, map[string]any{"status": "done"}).Want(409)
	agentUpdateIssue(t, root, director, reply, map[string]any{"status": "in_progress", "title": "not allowed"}).Want(409)
	agentUpdateIssue(t, root, director, reply, back).Want(200)
	finish(reply)
	record(`{"from":"in_review","to":"in_progress"}`)
	rework := start(root, pm, "in_progress")
	agentUpdateIssue(t, root, pm, rework, map[string]any{"status": report}).Want(409)
	revised := create(pm, rework, "Revised draft", design, root)
	if revised == child {
		t.Fatal("reused an old review")
	}
	finish(rework)
	move(revised, ux, start(revised, ux, design), review)
	move(revised, pm, start(revised, pm, review), "done")
	move(root, pm, start(root, pm, "in_progress"), report)
	move(root, director, start(root, director, report), "in_review")
	record(`{"from":"summary","to":"in_review"}`)
	pmReply := feedback(pm)
	agentUpdateIssue(t, root, pm, pmReply, back).Want(200)
	finish(pmReply)
	finish(start(root, pm, "in_progress"))

	// Owner reports an omitted deliverable after the initial acceptance.
	dbfx.Exec(t, `UPDATE issue SET status='done',assignee_type='member',assignee_id=$2 WHERE id=$1`, root, testUserID)
	record(`{"from":"in_review","to":"done"}`)
	late := feedback(director)
	agentUpdateIssue(t, root, director, late, map[string]any{"status": "in_progress", "suppress_run": true}).Want(409)
	agentUpdateIssue(t, root, director, late, back).Want(200)
	finish(late)
	record(`{"from":"done","to":"in_progress"}`)
	supplement := start(root, pm, "in_progress")
	agentUpdateIssue(t, root, pm, supplement, map[string]any{"status": report}).Want(409)
	finish(supplement)
	dbfx.Exec(t, `UPDATE issue SET status='done',assignee_type='member',assignee_id=$2 WHERE id=$1`, root, testUserID)
	record(`{"from":"in_review","to":"done"}`)
	delegateRun := feedback(director)
	source, err := h.Queries.GetAgentTask(t.Context(), parseUUID(delegateRun))
	if err != nil {
		t.Fatal(err)
	}
	postAgentComment(t, root, director, delegateRun, map[string]any{"parent_id": uuidToString(source.TriggerCommentID), "content": "[@PM](mention://agent/" + pm + ") Complete missing views."})
	finish(delegateRun)
	delegated, _ := claimTaskByRuntimeForTest(t, runtimeID)
	if delegated == nil {
		t.Fatal("no delegated run")
	}
	begin(delegated.ID)
	agentUpdateIssue(t, root, pm, delegated.ID, back).Want(200)
	finish(delegated.ID)
	finish(start(root, pm, "in_progress"))
	desktopReturn := workbenchRequest(t, "/api/issues/"+plain, map[string]any{"expected_revision": currentRevision(plain), "status": "in_progress", "handoff_note": "Review feedback", "description": "Updated scope"})
	desktopReturn.Method = "PUT"
	signDesktopFixture(t, h, desktopReturn)
	testutil.Call(t, h.VerifyWorkbenchDesktop(http.HandlerFunc(h.UpdateIssue)).ServeHTTP, withURLParam(desktopReturn, "id", plain)).Want(200)
	if status, kind, id := issueStatusAndAssignee(t, plain); status != "in_progress" || kind != "agent" || id != pm || pendingTaskCountForAgentIssue(t, plain, pm) != 1 {
		t.Fatal("desktop return did not queue one PM run")
	}
	finish(start(plain, pm, "in_progress"))
}
