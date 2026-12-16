package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type collaborationAccess struct {
	issue, root db.Issue
	source      sourceState
	discussion  workbenchDiscussion
	team        map[string]discussionProduct
	run         db.AgentTaskQueue
	project     string
}

// Restrict the shared thread to live private products of the same owner.
// Visibility is the intersection of the run originator and agent owner. A
// product name in the request body cannot add a project or an agent.
func (h *Handler) discussionProducts(r *http.Request) (map[string]discussionProduct, error) {
	ctx, cfg := r.Context(), h.Workbench
	ws := uuidToString(cfg.workspace)
	hidden, err := h.hiddenProjects(r, ws)
	if err != nil {
		return nil, err
	}
	products := map[string]discussionProduct{}
	for id, p := range cfg.products {
		if !hidden.CanSeeProject(id) {
			continue
		}
		def, project, err := issueworkflow.ForProject(ctx, h.Queries, cfg.workspace, id)
		if err != nil || def == nil || project.ArchivedAt.Valid || project.Visibility != "private" || project.LeadType.String != "agent" || project.LeadID != p.Lead {
			continue
		}
		step, ok := def.Step("in_progress")
		if !ok || step.Handler.Type != issueworkflow.HandlerAgent || step.Handler.ID != uuidToString(p.Lead) {
			continue
		}
		manager, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{WorkspaceID: cfg.workspace, ID: p.Lead})
		if err != nil || manager.ArchivedAt.Valid || manager.OwnerID != cfg.owner || manager.Visibility != "private" || manager.PermissionMode != "private" ||
			!h.canInvokeAgent(ctx, manager, "member", uuidToString(cfg.owner), "", ws) {
			continue
		}
		products[uuidToString(id)] = discussionProduct{Name: project.Title, Agent: uuidToString(p.Lead), Manager: manager.Name}
	}
	return products, nil
}

// Native mentions enqueue runs even on a reply or an edited comment. On a
// shared request, route agent handoffs through the bounded turn protocol.
func (h *Handler) refuseDiscussionRelay(w http.ResponseWriter, issue db.Issue, actorType, content string) bool {
	if actorType != "agent" || h.Workbench == nil || issue.WorkspaceID != h.Workbench.workspace {
		return false
	}
	if _, active := discussionOf(issue); !active || !hasAgentOrSquadMention(util.ParseMentions(content)) {
		return false
	}
	writeError(w, http.StatusConflict, "use issue collaborate for agent handoffs on the shared request")
	return true
}

func (h *Handler) loadCollaboration(w http.ResponseWriter, r *http.Request, id string) (*collaborationAccess, bool) {
	ctx, cfg := r.Context(), h.Workbench
	if cfg == nil || len(cfg.products) == 0 || ctxWorkspaceID(ctx) != uuidToString(cfg.workspace) || !h.FeatureFlags.IsEnabled(ctx, featureflags.PersonalWorkbench, false) {
		writeError(w, 403, "workbench unavailable")
		return nil, false
	}
	issue, ok := h.loadIssueForUser(w, r, id)
	if !ok {
		return nil, false
	}
	root := issue
	if productIssue(issue) {
		root, ok = h.loadIssueForUser(w, r, uuidToString(issue.ParentIssueID))
		if !ok {
			return nil, false
		}
	}
	source, ok := cfg.sourceOf(root)
	if !ok || root.ParentIssueID.Valid || !strings.HasPrefix(source.Key, cfg.organization+"/") {
		writeError(w, 404, "request unavailable")
		return nil, false
	}
	team, err := h.discussionProducts(r)
	lead := uuidToString(root.ProjectID)
	d, exists := discussionOf(root)
	if !exists {
		d = workbenchDiscussion{Version: source.Version, Lead: lead}
	}
	if err != nil || team[lead].Agent == "" || !d.accepts(team) || (root.ID != issue.ID && !cfg.matchesBranch(root, issue, d)) {
		writeError(w, 403, "check the private projects and their current managers")
		return nil, false
	}
	access := &collaborationAccess{issue: issue, root: root, discussion: d, team: team, source: source}
	if h.hasWorkbenchAccess(r) {
		return access, true
	}
	task := h.agentRunOnIssue(r, "agent", issue)
	if r.Header.Get("X-Actor-Source") != "task_token" || task == nil || task.OriginatorUserID != cfg.owner || task.Status != "running" || uuidToString(task.AgentID) != r.Header.Get("X-Agent-ID") {
		writeError(w, 403, "use the current assignment")
		return nil, false
	}
	access.run = *task
	if cfg.currentRun(r, issue, task) && (cfg.products[issue.ProjectID].Lead == task.AgentID || (issue.ID == root.ID && task.AgentID == cfg.director)) {
		access.project = uuidToString(issue.ProjectID)
		return access, true
	}
	// An invited PM can discuss only this request in the native turn for
	// its invitation. A regular mention or a task on a sibling cannot speak
	// for the participant or acquire its upstream project permissions.
	if issue.ID == root.ID && d.Phase == "discussion" && d.Turn != lead && d.Members[d.Turn].Agent == uuidToString(task.AgentID) &&
		(task.TriggerCommentID == d.Last || slices.Contains(task.CoalescedCommentIds, d.Last) || slices.Contains(task.DeliveredCommentIds, d.Last)) {
		access.project = d.Turn
		return access, true
	}
	writeError(w, 403, "only the assigned manager or the invited participant can act here")
	return nil, false
}

func (h *Handler) WorkbenchCollaboration(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	a, ok := h.loadCollaboration(w, r, r.URL.Query().Get("id"))
	if !ok {
		return
	}
	ctx := r.Context()
	var messages json.RawMessage
	err := h.DB.QueryRow(ctx, `SELECT COALESCE(jsonb_agg(jsonb_build_object(
        'id',id,'author_type',author_type,'author_id',author_id,'action',actor_source_label,
        'content',content,'created_at',created_at) ORDER BY created_at,id),'[]')
        FROM comment WHERE workspace_id=$1 AND issue_id=$2 AND (id=$3 OR parent_id=$3)
        AND actor_source=$4 AND deleted_at IS NULL`, a.root.WorkspaceID, a.root.ID, a.discussion.Thread, discussionOrigin).Scan(&messages)
	if err != nil {
		writeError(w, 500, "could not read the shared thread")
		return
	}
	children, err := h.Queries.ListChildIssues(ctx, a.root.ID)
	if err != nil {
		writeError(w, 500, "could not read product tasks")
		return
	}
	prefix := h.getIssuePrefix(ctx, a.root.WorkspaceID)
	tasks := []map[string]any{}
	for _, child := range children {
		if !h.Workbench.matchesBranch(a.root, child, a.discussion) {
			continue
		}
		tasks = append(tasks, map[string]any{"id": child.ID, "identifier": fmt.Sprintf("%s-%d", prefix, child.Number), "project_id": child.ProjectID,
			"title": child.Title, "status": child.Status, "revision": child.Revision, "delivery": parseIssueMetadata(child.Metadata)[deliveryKey]})
	}
	writeJSON(w, 200, map[string]any{"id": a.issue.ID, "revision": a.issue.Revision, "root_id": a.root.ID, "version": a.source.Version,
		"paused": a.source.paused() || a.source.Version != a.discussion.Version, "products": a.team, "discussion": a.discussion, "messages": messages, "tasks": tasks})
}

func (h *Handler) SetWorkbenchCollaboration(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in collaborationRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF || !in.clean() {
		writeError(w, 400, "include the issue, version, revision and plain text without mentions")
		return
	}
	if (in.Action == "decide" || in.Action == "restart") && !h.workbenchOwnerAction(r) {
		writeError(w, 403, "only the owner can answer from the workbench")
		return
	}
	r = h.withWakeupActor(r)
	a, ok := h.loadCollaboration(w, r, in.ID)
	if !ok {
		return
	}
	cfg := h.Workbench
	d := &a.discussion
	if in.Action == "restart" {
		h.restartDiscussion(w, r, a, in)
		return
	}
	if a.issue.Revision != in.Revision || a.source.Version != in.Version || d.Version != in.Version || a.source.paused() || a.root.Status != "in_progress" || a.root.AssigneeType.String != "agent" || a.root.AssigneeID != cfg.products[a.root.ProjectID].Lead {
		writeError(w, 409, "reload the current request and its source version")
		return
	}
	if in.Action != "decide" && (a.project == "" || a.team[a.project].Agent != uuidToString(a.run.AgentID)) {
		writeError(w, 403, "a current product manager assignment is required")
		return
	}
	if (a.issue.ID != a.root.ID) != (in.Action == "deliver") {
		writeError(w, 409, "discuss on the main request and deliver from the assigned product task")
		return
	}
	if in.Action == "launch" {
		if a.project != d.Lead || d.Phase != "working" {
			writeError(w, 409, "only the lead can resume a published plan")
			return
		}
		h.launchDiscussion(w, r, a)
		return
	}
	id := dbid.NewV7()
	parent := d.Thread
	var message string
	if in.Action == "deliver" {
		if !d.executing() || a.issue.Status != "in_progress" || in.Message == "" {
			writeError(w, 409, "provide the reviewed result on the assigned product task")
			return
		}
		message = in.Message
	} else {
		var err error
		message, err = d.advance(in, a.project, a.team, id)
		if err != nil {
			writeError(w, 409, err.Error())
			return
		}
	}
	if !validDiscussionText(message) {
		writeError(w, 400, "automatic mentions are restricted to the current turn")
		return
	}
	if d.Turn != "" {
		target := a.team[d.Turn]
		agent, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{WorkspaceID: cfg.workspace, ID: parseUUID(target.Agent)})
		if err != nil {
			writeError(w, 409, "participant unavailable")
			return
		}
		verdict, err := service.AgentReadiness(r.Context(), h.runtimeLookup(obsmetrics.RuntimeLookupSourceComment), agent)
		if err != nil || verdict.Blocked() {
			writeError(w, 409, "check the participant's runtime")
			return
		}
		message = "[@PM](mention://agent/" + target.Agent + ")\n\n" + message
	}
	created, err := h.commitDiscussion(r, a, in.Action, id, parent, message)
	if err != nil {
		var conflict *discussionConflict
		if errors.As(err, &conflict) {
			writeError(w, 409, conflict.Error())
		} else {
			writeError(w, 409, "check the current discussion, product reviews and request revision")
		}
		return
	}
	outcomes := h.publishDiscussion(r, a, created)
	if in.Action == "plan" && d.Phase == "working" {
		h.launchDiscussion(w, r, a)
		return
	}
	writeJSON(w, 200, map[string]any{"acknowledged": true, "comment_id": created.ID, "trigger_outcomes": outcomes, "phase": d.Phase})
}

func (h *Handler) launchDiscussion(w http.ResponseWriter, r *http.Request, a *collaborationAccess) {
	if err := h.launchProducts(r, a.root, a.discussion, a.run); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"acknowledged": true, "phase": a.discussion.Phase})
}

type discussionConflict struct{ error }

func (h *Handler) commitDiscussion(r *http.Request, a *collaborationAccess, action string, id, parent pgtype.UUID, message string) (db.CreateCommentRow, error) {
	ctx, cfg := r.Context(), h.Workbench
	author, actor := "agent", a.run.AgentID
	if action == "decide" {
		author, actor = "member", cfg.owner
	}
	input := db.CreateCommentParams{ID: id, WorkspaceID: cfg.workspace, IssueID: a.root.ID, ParentID: parent, SourceTaskID: a.run.ID,
		AuthorType: author, AuthorID: actor, Type: "comment", Content: message,
		ActorSource: pgtype.Text{String: discussionOrigin, Valid: true}, ActorSourceLabel: pgtype.Text{String: action, Valid: true}}
	var cancelled []db.AgentTaskQueue
	created, err := wakeupWrite(h, r, func(q *db.Queries) (db.CreateCommentRow, error) {
		var empty db.CreateCommentRow
		root, err := q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{ID: a.root.ID, WorkspaceID: cfg.workspace})
		if err != nil {
			return empty, err
		}
		if root.Revision != a.root.Revision {
			// Product deliveries use the product revision. Concurrent sibling
			// results only touch the root's activity and may safely serialize.
			if action != "deliver" || root.Status != a.root.Status || root.AssigneeID != a.root.AssigneeID || !slices.Equal(root.Metadata, a.root.Metadata) {
				return empty, errors.New("request changed")
			}
		}
		if a.run.ID.Valid {
			task, err := q.GetAgentTaskInWorkspace(ctx, db.GetAgentTaskInWorkspaceParams{ID: a.run.ID, WorkspaceID: cfg.workspace})
			if err != nil || task.Status != "running" || task.AgentID != actor || task.IssueID != a.issue.ID || task.OriginatorUserID != cfg.owner {
				return empty, errors.New("assignment changed")
			}
		}
		if !parent.Valid {
			children, err := q.ListChildIssues(ctx, root.ID)
			if err != nil {
				return empty, err
			}
			for _, child := range children {
				if !productIssue(child) && child.Status != "done" && child.Status != "cancelled" {
					return empty, &discussionConflict{errors.New("complete the active design review before splitting the request")}
				}
			}
		}
		if action == "report" {
			if err := cfg.checkDeliveries(ctx, q, root, a.discussion); err != nil {
				return empty, &discussionConflict{err}
			}
		}
		if action == "deliver" {
			a.issue, cancelled, err = h.finishProduct(ctx, q, a.issue, id, a.run)
			if err != nil {
				return empty, err
			}
		}
		// A replacement delivery invalidates the last report until the
		// lead has reviewed the new evidence and posted another one.
		if action != "deliver" || a.discussion.Report.Valid {
			if action == "deliver" {
				a.discussion.Phase, a.discussion.Report = "working", pgtype.UUID{}
			}
			raw, _ := json.Marshal(a.discussion)
			value, _ := json.Marshal(string(raw))
			if len(value) > 6200 {
				return empty, &discussionConflict{errors.New("shorten the summary and keep details in the thread")}
			}
			if _, err = q.SetIssueMetadataKey(ctx, db.SetIssueMetadataKeyParams{WorkspaceID: cfg.workspace, ID: root.ID, Key: discussionKey, Value: value}); err != nil {
				return empty, err
			}
		}
		comment, err := q.CreateComment(ctx, input)
		if err != nil {
			return empty, err
		}
		a.root, err = q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: cfg.workspace, ID: root.ID})
		return comment, err
	})
	if err == nil && action == "deliver" {
		h.broadcastCancelledWakeups(ctx, cfg.workspace, cancelled)
	}
	return created, err
}

func (h *Handler) publishDiscussion(r *http.Request, a *collaborationAccess, created db.CreateCommentRow) []CommentTriggerOutcome {
	ctx := r.Context()
	root, comment := a.root, created.Comment()
	ws, actor := uuidToString(root.WorkspaceID), uuidToString(comment.AuthorID)
	prefix := h.getIssuePrefix(ctx, root.WorkspaceID)
	h.publishCreatedComment(root, created, commentToResponse(comment, nil, nil))
	h.publish(protocol.EventIssueUpdated, ws, comment.AuthorType, actor, map[string]any{"issue": issueToResponse(root, prefix)})
	if a.issue.ID != root.ID {
		h.publish(protocol.EventIssueUpdated, ws, comment.AuthorType, actor, map[string]any{"issue": issueToResponse(a.issue, prefix), "status_changed": true, "prev_status": "in_progress"})
		h.processChildEvents(ctx, root.ID)
	}
	if a.discussion.Turn == "" {
		return nil
	}
	var parent *db.Comment
	if comment.ParentID.Valid {
		if thread, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{ID: comment.ParentID, WorkspaceID: root.WorkspaceID}); err == nil {
			parent = &thread
		}
	}
	h.TaskService.AutoUnresolveThreadOnReply(ctx, parent, ws, comment.AuthorType, actor, comment.SourceTaskID)
	outcomes, _ := h.triggerTasksForComment(ctx, root, comment, parent, comment.AuthorType, actor, uuidToString(h.Workbench.owner), nil, commentSteerRequest{})
	return outcomes
}
