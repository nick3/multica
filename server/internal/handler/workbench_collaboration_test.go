package handler

import (
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// Use the native runtime claim, start and completion endpoints throughout.
// The two simulated PMs have different private projects and task tokens.
func TestWorkbenchCollaboration(t *testing.T) {
	seedTestCatalog(t)
	runtimeID := dbfx.Runtime(t, "Local collaboration test")
	director := dbfx.Agent(t, "Coordinator", runtimeID)
	lead := dbfx.Agent(t, "Authoring manager", runtimeID)
	peer := dbfx.Agent(t, "Insights manager", runtimeID)
	designer := dbfx.Agent(t, "Design", runtimeID)
	h := useWorkbenchForTest(t, testWorkspaceID, testWorkspaceID)
	cfg := h.Workbench
	cfg.organization, cfg.routes, cfg.director = "org", nil, parseUUID(director)
	cfg.products = map[pgtype.UUID]workbenchProduct{}
	custom := func(name string) map[string]any {
		return map[string]any{"new_status": map[string]any{"name": name, "category": "started"}}
	}
	var design, review, summary string
	product := func(name, pm string) string {
		t.Helper()
		project := dbfx.Project(t, name, testutil.Cols{"visibility": "private", "lead_type": "agent", "lead_id": pm})
		addProjectMemberRow(t, project, testUserID)
		steps := []map[string]any{{"status_key": "backlog"}, {"status_key": "in_progress"}, custom("Design"), custom("Peer review"), custom("Report"), {"status_key": "in_review"}, {"status_key": "blocked"}}
		if design != "" {
			steps[2], steps[3], steps[4] = map[string]any{"status_key": design}, map[string]any{"status_key": review}, map[string]any{"status_key": summary}
		}
		workflow := createTestWorkflowSteps(t, name+" delivery", steps)
		design, review, summary = workflow.Steps[3].StatusKey, workflow.Steps[4].StatusKey, workflow.Steps[5].StatusKey
		setProjectWorkflow(t, project, map[string]any{"workflow_id": workflow.ID}).Want(200)
		bind := func(key, kind, id, next, back string) {
			t.Helper()
			data := map[string]any{"handler": map[string]any{"type": kind, "id": id}, "instructions": "Process assigned work", "next_status_key": next, "back_status_key": back}
			setWorkflowHandoff(t, workflow.ID, key, data).Want(200)
		}
		bind("in_progress", "agent", pm, summary, "")
		bind(design, "agent", designer, review, "")
		bind(review, "agent", pm, "done", design)
		bind(summary, "agent", director, "in_review", "in_progress")
		bind("in_review", "member", testUserID, "", "")
		cfg.products[parseUUID(project)] = workbenchProduct{Project: parseUUID(project), Lead: parseUUID(pm)}
		return project
	}
	first, second := product("Authoring", lead), product("Insights", peer)
	input := workbenchIntakeRequest{Organization: "org", Space: "test", Name: "North", Item: "product-request", Updated: 100, Title: "Share a versioned resource", Project: first, Dispatch: true}
	var main IssueResponse
	testutil.Call(t, h.WorkbenchIntake, workbenchRequest(t, "/api/workbench/intake", input)).Want(201).JSON(&main)
	root := main.ID
	cleanupAutopilotChildIssue(t, root)
	const path = "/api/workbench/collaboration"
	begin := func() db.AgentTaskQueue {
		t.Helper()
		claim, _ := claimTaskByRuntimeForTest(t, runtimeID)
		if claim == nil {
			t.Fatal("expected a native run")
		}
		req := newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+claim.ID+"/start", nil)
		testutil.Call(t, h.StartTask, withURLParam(req, "taskId", claim.ID)).Want(200)
		task, err := h.Queries.GetAgentTask(t.Context(), parseUUID(claim.ID))
		if err != nil || task.Status != "running" || task.OriginatorUserID != cfg.owner {
			t.Fatal("missing owner attribution on native run", err)
		}
		return task
	}
	finish := func(task db.AgentTaskQueue) {
		t.Helper()
		if resp := completeTaskViaHandler(t, uuidToString(task.ID), "Simulated output"); resp.Code != 200 {
			t.Fatalf("completion failed: %d", resp.Code)
		}
	}
	expect := func(issue, agent string) db.AgentTaskQueue {
		t.Helper()
		if n := pendingTaskCountForAgentIssue(t, issue, agent); n != 1 {
			t.Fatalf("expected one pending run, got %d", n)
		}
		task := begin()
		if task.IssueID != parseUUID(issue) || task.AgentID != parseUUID(agent) {
			t.Fatal("unexpected wakeup target")
		}
		return task
	}
	request := func(task db.AgentTaskQueue, endpoint string, body any) *http.Request {
		req := workbenchRequest(t, endpoint, body)
		if task.ID.Valid {
			req.Header.Set("X-Actor-Source", "task_token")
			req.Header.Set("X-Agent-ID", uuidToString(task.AgentID))
			req.Header.Set("X-Task-ID", uuidToString(task.ID))
		}
		return req
	}
	revision := func(id string) int64 { return int64(readWorkbenchCard(t, h, id)["revision"].(float64)) }
	owner := db.AgentTaskQueue{}
	act := func(task db.AgentTaskQueue, in collaborationRequest, want int) {
		t.Helper()
		if in.ID == "" {
			in.ID = root
		}
		if in.Version == 0 {
			in.Version = 100
		}
		if in.Revision == 0 {
			in.Revision = revision(in.ID)
		}
		testutil.Call(t, h.SetWorkbenchCollaboration, request(task, path, in)).Want(want)
	}
	move := func(task db.AgentTaskQueue, status string, want int) {
		t.Helper()
		agentUpdateIssue(t, uuidToString(task.IssueID), uuidToString(task.AgentID), uuidToString(task.ID), map[string]any{"status": status}).Want(want)
	}
	initial := expect(root, lead)
	ask := collaborationRequest{Action: "ask", Project: second, Message: "Can you consume immutable snapshots?", Revision: revision(root)}
	act(owner, ask, 403)
	dbfx.Exec(t, "DELETE FROM project_member WHERE project_id=$1 AND user_id=$2", second, testUserID)
	act(initial, ask, 409)
	addProjectMemberRow(t, second, testUserID)
	act(initial, collaborationRequest{Action: "ask", Project: second, Version: 99, Message: "Old version"}, 409)
	act(initial, collaborationRequest{Action: "ask", Project: first, Message: "Self"}, 409)
	act(initial, collaborationRequest{Action: "ask", Project: second, Message: "[@Other](mention://agent/" + director + ")"}, 400)
	act(initial, ask, 200)
	act(initial, ask, 409)
	relay := map[string]any{"content": "[@Other](mention://agent/" + director + ")"}
	req := request(initial, "/api/issues/"+root+"/comments", relay)
	testutil.Call(t, h.CreateComment, withURLParam(req, "id", root)).Want(409)
	// A question can carry a mention in its own text even without a comment body.
	question := exportQuestionBody("")["question"].(map[string]any)
	question["text"] = relay["content"]
	questionBody := map[string]any{"question": question}
	req = request(owner, "/api/issues/"+root+"/comments", questionBody)
	testutil.Call(t, h.CreateComment, withURLParam(req, "id", root)).Want(http.StatusForbidden)
	req = request(initial, "/api/issues/"+root+"/comments", questionBody)
	testutil.Call(t, h.CreateComment, withURLParam(req, "id", root)).Want(http.StatusConflict)
	if pendingTaskCountForAgentIssue(t, root, director) != 0 {
		t.Fatal("agent mention bypassed the current discussion turn")
	}
	move(initial, summary, 409)
	finish(initial)
	invited := expect(root, peer)
	enableTestLibrary(t, h, second)
	var refs struct {
		Project string `json:"project_id"`
		Edition string `json:"edition"`
	}
	testutil.Call(t, h.WorkbenchMemory, request(invited, "/api/workbench/memory", nil)).Want(200).JSON(&refs)
	if refs.Project != second || refs.Edition != "" {
		t.Fatal("guest received another product's context")
	}
	testutil.Call(t, h.RecordWorkbenchLesson, request(invited, "/api/workbench/memory", nil)).Want(403)
	act(invited, collaborationRequest{Action: "ask", Project: first, Message: "Redirect"}, 409)
	testutil.Call(t, h.WorkbenchAssignment, request(invited, "/api/workbench/assignment", nil)).Want(403)
	act(invited, collaborationRequest{Action: "reply", Position: "question", Message: "Which revision should be used after an edit?"}, 200)
	finish(invited)
	leadTurn := expect(root, lead)
	plan := collaborationRequest{Action: "plan", Consensus: "Immutable resource", Dependencies: "Emit revision before analysis", Acceptance: "Both sides use one revision", Work: map[string]string{first: "Upload resource", second: "Analyze snapshot"}}
	act(leadTurn, plan, 409)
	act(leadTurn, collaborationRequest{Action: "ask", Project: second, Message: "Use the first revision. Can analysis start at capture?"}, 200)
	finish(leadTurn)
	peerTurn := expect(root, peer)
	act(peerTurn, collaborationRequest{Action: "reply", Position: "disagree", Message: "I prefer the latest available revision at capture"}, 200)
	finish(peerTurn)
	consolidate := expect(root, lead)
	plan.Dispute = "First revision or latest at capture?"
	act(consolidate, plan, 200)
	act(consolidate, collaborationRequest{Action: "launch"}, 409)
	decision := collaborationRequest{Action: "decide", Message: "Use latest at capture"}
	act(consolidate, decision, 403)
	finish(consolidate)
	if pendingTaskCountForAgentIssue(t, root, lead)+pendingTaskCountForAgentIssue(t, root, peer) != 0 {
		t.Fatal("decision loop")
	}
	if readWorkbenchCard(t, h, root)["question"] != plan.Dispute {
		t.Fatal("owner decision missing from board")
	}
	decision.Revision = revision(root)
	act(owner, decision, 200)
	act(owner, decision, 409)
	resume := expect(root, lead)
	plan.Dispute = ""
	plan.Consensus = "Freeze latest revision at capture"
	act(resume, plan, 200)
	act(resume, collaborationRequest{Action: "launch"}, 200)
	report := collaborationRequest{Action: "report", Message: "Upload and analysis both verified"}
	act(resume, report, 409)
	finish(resume)
	one, two := begin(), begin()
	if one.AgentID == parseUUID(peer) {
		one, two = two, one
	}
	firstTask, secondTask := uuidToString(one.IssueID), uuidToString(two.IssueID)
	cleanupAutopilotChildIssue(t, firstTask)
	cleanupAutopilotChildIssue(t, secondTask)
	if one.IssueID != productIssueID(parseUUID(root), 100, first) || two.IssueID != productIssueID(parseUUID(root), 100, second) || one.AgentID != parseUUID(lead) || two.AgentID != parseUUID(peer) {
		t.Fatal("unexpected product fan-out")
	}
	for _, task := range []db.AgentTaskQueue{one, two} {
		testutil.Call(t, h.WorkbenchAssignment, request(task, "/api/workbench/assignment", nil)).Want(200)
		move(task, summary, 409)
		move(task, "done", 409)
	}
	delivery := collaborationRequest{Action: "deliver", ID: firstTask, Message: "Published immutable resource"}
	act(two, delivery, 403)
	act(one, delivery, 409)
	scope := func(task db.AgentTaskQueue, in productDecisionRequest) {
		t.Helper()
		in.ID = uuidToString(task.IssueID)
		in.Version, in.Revision, in.Reason = 100, revision(in.ID), "Scope confirmed"
		testutil.Call(t, h.SetWorkbenchScope, request(task, "/api/workbench/scope", in)).Want(200)
	}
	scope(one, productDecisionRequest{Edition: "standard"})
	act(one, delivery, 200)
	finish(one)
	if pendingTaskCountForAgentIssue(t, root, lead) != 0 {
		t.Fatal("woke before all results")
	}
	const link = "https://www.figma.com/design/exampleFile/?node-id="
	// This product has no registered files or pages.
	cfg.autoCopy = scopedCopy
	scope(two, productDecisionRequest{Edition: "school", School: "North", Page: link + "2-3", Frame: link + "3-5"})
	testutil.Call(t, h.WorkbenchDesignFile, request(two, "/api/workbench/design-file", nil)).Want(200)
	delivery.ID, delivery.Message = secondTask, "Analysis verified against snapshot"
	act(two, delivery, 409)
	create := func(project string, want int) string {
		t.Helper()
		body := map[string]any{"title": "Product screen", "parent_issue_id": secondTask, "project_id": project, "status": design}
		result := testutil.Call(t, h.CreateIssue, request(two, "/api/issues", body)).Want(want)
		var child IssueResponse
		if want == 201 {
			result.JSON(&child)
		}
		return child.ID
	}
	create(first, 409)
	child := create(second, 201)
	cleanupAutopilotChildIssue(t, child)
	finish(two)
	designRun := expect(child, designer)
	var auto struct {
		File, Page  string
		SourceFrame string `json:"source_frame"`
		SamePage    bool   `json:"same_page"`
	}
	testutil.Call(t, h.WorkbenchDraft, request(designRun, "/api/workbench/draft", nil)).Want(200).JSON(&auto)
	if auto.File != "exampleFile" || auto.Page != "2:3" || auto.SourceFrame != "3:5" || !auto.SamePage || readWorkbenchCard(t, h, child)["waiting_draft"] != false {
		t.Fatal("unregistered page was not bound to the current design")
	}
	cfg.autoCopy = registeredCopy
	testutil.Call(t, h.WorkbenchDraft, request(designRun, "/api/workbench/draft", nil)).Want(403)
	cfg.autoCopy = scopedCopy
	// A competing product registration must invalidate access immediately.
	p := cfg.products[parseUUID(first)]
	p.Designs = []workbenchDesign{{File: "exampleFile", Page: "9:1", Edition: "standard"}}
	cfg.products[parseUUID(first)] = p
	testutil.Call(t, h.WorkbenchDraft, request(designRun, "/api/workbench/draft", nil)).Want(403)
	p.Designs = nil
	cfg.products[parseUUID(first)] = p
	testutil.Call(t, h.WorkbenchDraft, request(designRun, "/api/workbench/draft", nil)).Want(200)
	card := readWorkbenchCard(t, h, secondTask)
	grant := map[string]any{"id": secondTask, "revision": card["revision"], "link": link + "5-6", "scope": card["product_scope"]}
	testutil.Call(t, h.SetWorkbenchDraft, request(owner, "/api/workbench/draft", grant)).Want(200)
	testutil.Call(t, h.WorkbenchDraft, request(designRun, "/api/workbench/draft", nil)).Want(200)
	move(designRun, review, 200)
	finish(designRun)
	check := expect(child, peer)
	testutil.Call(t, h.WorkbenchAssignment, request(check, "/api/workbench/assignment", nil)).Want(200)
	testutil.Call(t, h.WorkbenchMemory, request(check, "/api/workbench/memory", nil)).Want(200)
	testutil.Call(t, h.RecordWorkbenchLesson, request(check, "/api/workbench/memory", nil)).Want(403)
	move(check, "done", 200)
	finish(check)
	ready := expect(secondTask, peer)
	act(ready, delivery, 200)
	finish(ready)
	final := expect(root, lead)
	move(final, summary, 409)
	act(final, report, 200)
	move(final, summary, 200)
	finish(final)
	reviewRun := expect(root, director)
	var state struct {
		Discussion workbenchDiscussion
		Messages   []struct{ Content string }
		Tasks      []struct{ Status string }
	}
	testutil.Call(t, h.WorkbenchCollaboration, request(reviewRun, path+"?id="+root, nil)).Want(200).JSON(&state)
	if state.Discussion.Phase != "reported" || len(state.Tasks) != 2 || len(state.Messages) != 10 || !strings.Contains(state.Messages[5].Content, decision.Message) || state.Messages[9].Content != report.Message {
		t.Fatalf("unexpected shared discussion: %#v", state)
	}
	move(reviewRun, "in_review", 200)
	finish(reviewRun)
	status, kind, assignee := issueStatusAndAssignee(t, root)
	if status != "in_review" || kind != "member" || assignee != testUserID {
		t.Fatal("main issue did not reach the owner for acceptance")
	}
	// An upstream revision invalidates the prior thread, every draft and
	// all product deliveries. Only a fresh owner action starts a new run.
	restart := func(version int64) {
		t.Helper()
		input.Updated = version
		input.Dispatch = false
		testutil.Call(t, h.WorkbenchIntake, workbenchRequest(t, "/api/workbench/intake", input)).Want(200)
		ack := map[string]any{"id": root, "revision": revision(root), "version": version}
		reset := collaborationRequest{Action: "restart", Version: version}
		act(owner, reset, 409)
		testutil.Call(t, h.AcknowledgeWorkbenchSource, request(owner, "/api/workbench/acknowledge", ack)).Want(200)
		act(owner, reset, 200)
		act(owner, reset, 409)
	}
	restart(101)
	fresh := expect(root, lead)
	act(fresh, collaborationRequest{Action: "ask", Project: second, Message: "Old input"}, 409)
	act(fresh, collaborationRequest{Action: "ask", Version: 101, Project: second, Message: "New boundary?"}, 200)
	finish(fresh)
	confirm := expect(root, peer)
	act(confirm, collaborationRequest{Action: "reply", Position: "agree", Version: 101, Message: "Agreed"}, 200)
	finish(confirm)
	publish := expect(root, lead)
	plan.Version = 101
	act(publish, plan, 200)
	finish(publish)
	newOne, newTwo := begin(), begin()
	for _, run := range []db.AgentTaskQueue{newOne, newTwo} {
		if run.IssueID == one.IssueID || run.IssueID == two.IssueID {
			t.Fatal("reused previous version")
		}
		cleanupAutopilotChildIssue(t, uuidToString(run.IssueID))
	}
	restart(102)
	for _, run := range []db.AgentTaskQueue{newOne, newTwo} {
		testutil.Call(t, h.WorkbenchAssignment, request(run, "/api/workbench/assignment", nil)).Want(403)
		if status, _, _ := issueStatusAndAssignee(t, uuidToString(run.IssueID)); status != "cancelled" {
			t.Fatal("old branch is still active")
		}
	}
	if status, _, _ := issueStatusAndAssignee(t, firstTask); status != "done" {
		t.Fatal("lost historical delivery")
	}
	finish(expect(root, lead))
}

func TestWorkbenchCollaborationRounds(t *testing.T) {
	team := map[string]discussionProduct{}
	for _, project := range []string{"authoring", "insights", "practice", "media"} {
		team[project] = discussionProduct{Name: project, Agent: project + "-manager"}
	}
	d := workbenchDiscussion{Lead: "authoring", Version: 1}
	advance := func(actor string, in collaborationRequest, wantOK bool) {
		t.Helper()
		if _, err := d.advance(in, actor, team, dbid.NewV7()); (err == nil) != wantOK {
			t.Fatalf("%s acting as %s: %v", in.Action, actor, err)
		}
	}
	plan := collaborationRequest{Action: "plan", Consensus: "Use the frozen revision", Dependencies: "Authoring first", Acceptance: "Same revision on every client", Work: map[string]string{d.Lead: "Publish revision"}}
	for _, project := range []string{"insights", "practice", "media"} {
		ask := collaborationRequest{Action: "ask", Project: project, Message: "Confirm the revision"}
		for round := 1; round <= maxProductRounds; round++ {
			advance(d.Lead, ask, true)
			advance(d.Lead, plan, false)
			reply := collaborationRequest{Action: "reply", Position: "agree", Message: "Confirmed"}
			advance(project, reply, true)
			advance(project, reply, false)
		}
		advance(d.Lead, ask, false)
		advance(d.Lead, plan, false)
		plan.Work[project] = "Verify the consumer"
	}
	advance(d.Lead, plan, true)
	if d.Phase != "working" || d.Turn != "" || d.Decision.Valid || len(d.Members) != 4 {
		t.Fatal("an agreed plan should immediately release all four products")
	}
	advance(d.Lead, plan, false)
}
