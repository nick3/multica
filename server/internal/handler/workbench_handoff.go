package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (cfg *PersonalWorkbench) sourceOf(issue db.Issue) (sourceState, bool) {
	var source sourceState
	if cfg == nil || issue.WorkspaceID != cfg.workspace || json.Unmarshal(issue.Metadata, &source) != nil || source.Key == "" || cfg.issueID(source.Key) != issue.ID {
		return sourceState{}, false
	}
	return source, true
}

// Use the entry into this workflow step, not the mutable issue revision.
// Notes, scope grants and retries during one round resolve to the same task.
func (h *Handler) workbenchChildID(r *http.Request, parentID, projectID pgtype.UUID, def *issueworkflow.Definition, req CreateIssueRequest, status string, assignee pgtype.UUID) (pgtype.UUID, int64, map[string]json.RawMessage, error) {
	var none pgtype.UUID
	cfg := h.Workbench
	if cfg == nil || !parentID.Valid || h.resolveWorkspaceID(r) != uuidToString(cfg.workspace) || (!isMachineCredentialActor(r) && !middleware.IsPersonalAccessToken(r.Context())) {
		return none, 0, nil, nil
	}
	ctx := r.Context()
	parent, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: parentID, WorkspaceID: cfg.workspace})
	if err != nil {
		return none, 0, nil, errors.New("cannot verify parent issue")
	}
	source, managed := cfg.productSource(ctx, h.Queries, parent)
	if _, coordinating := discussionOf(parent); coordinating || (productIssue(parent) && !managed) {
		return none, 0, nil, errors.New("create design tasks under the current product assignment")
	}
	if !managed {
		if parent.ParentIssueID.Valid {
			root, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: parent.ParentIssueID, WorkspaceID: cfg.workspace})
			if _, imported := cfg.sourceOf(root); err != nil || imported || productIssue(root) {
				return none, 0, nil, errors.New("attach design tasks directly to the source request")
			}
		}
		return none, 0, nil, nil
	}
	run := h.agentRunOnIssue(r, "agent", parent)
	if source.paused() || !cfg.currentRun(r, parent, run) || parent.Status != "in_progress" || projectID != parent.ProjectID || def == nil || req.AssigneeID != nil || req.AssigneeType != nil {
		return none, 0, nil, errors.New("only the product lead can delegate from the current request")
	}
	lead, _ := def.Step(parent.Status)
	design, _ := def.Step(status)
	review, _ := def.Step(design.NextStatusKey)
	if !assignee.Valid || assignee == run.AgentID || design.Handler.Type != issueworkflow.HandlerAgent || lead.Handler.ID != uuidToString(run.AgentID) ||
		review.Handler.Type != issueworkflow.HandlerAgent || review.Handler.ID != lead.Handler.ID || review.BackStatusKey != status || review.NextStatusKey != "done" {
		return none, 0, nil, errors.New("design must return to the product lead for review")
	}
	var metadata map[string]json.RawMessage
	if len(cfg.products) > 0 {
		decision, ok := cfg.productDecision(parent, source)
		if !ok || decision.Frame == "" || cfg.products[projectID].Lead != run.AgentID {
			return none, 0, nil, errors.New("record the edition, source page and frame on this product request first")
		}
		value, _ := json.Marshal(scopeText(parent))
		metadata = map[string]json.RawMessage{scopeKey: value}
	}
	var entry pgtype.UUID
	err = h.DB.QueryRow(ctx, `SELECT id FROM activity_log
		WHERE workspace_id=$1 AND issue_id=$2 AND action='status_changed'
		ORDER BY created_at DESC, id DESC LIMIT 1`, cfg.workspace, parent.ID).Scan(&entry)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return none, 0, nil, errors.New("cannot verify the current review round")
	}
	name := fmt.Sprintf("design/%d/%x", source.Version, entry.Bytes)
	return pgtype.UUID{Bytes: uuid.NewSHA1(parent.ID.Bytes, []byte(name+scopeText(parent))), Valid: true}, parent.Revision, metadata, nil
}

func (cfg *PersonalWorkbench) currentRun(r *http.Request, issue db.Issue, run *db.AgentTaskQueue) bool {
	return r.Header.Get("X-Actor-Source") == "task_token" && run != nil && run.Status == "running" && run.IssueID == issue.ID &&
		run.AgentID == issue.AssigneeID && issue.AssigneeType.String == "agent" && run.OriginatorUserID == cfg.owner &&
		uuidToString(run.AgentID) == r.Header.Get("X-Agent-ID") && (!run.WorkflowStep.Valid || run.WorkflowStep.String == issue.Status)
}

func (h *Handler) existingWorkbenchChild(w http.ResponseWriter, r *http.Request, id, parentID, projectID pgtype.UUID) bool {
	cfg := h.Workbench
	child, err := h.Queries.GetIssueInWorkspace(r.Context(), db.GetIssueInWorkspaceParams{ID: id, WorkspaceID: cfg.workspace})
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	if err != nil || child.ParentIssueID != parentID || child.ProjectID != projectID {
		writeError(w, http.StatusConflict, "review the current design task before retrying")
		return true
	}
	h.writeIssueForCaller(w, r, child)
	return true
}

// Scope the guard to imported requests, product tasks and their designs. An agent
// follows the published project workflow. A model output, stopped run or
// cancelled child cannot substitute for an independent review.
func (h *Handler) checkWorkbenchHandoff(r *http.Request, prev db.Issue, params *db.UpdateIssueParams, run *db.AgentTaskQueue, hand *workflowHandoff, touched, statusOnly bool) error {
	cfg := h.Workbench
	if cfg == nil || prev.WorkspaceID != cfg.workspace {
		return nil
	}
	moving := params.Status.Valid && params.Status.String != prev.Status
	reparented := params.ParentIssueID != prev.ParentIssueID || params.ProjectID != prev.ProjectID
	if !touched && !moving && !reparented {
		return nil
	}
	ctx := r.Context()
	root := prev
	if productIssue(prev) {
		return h.checkProductTransition(r, prev, params, touched || reparented, hand)
	}
	if prev.ParentIssueID.Valid {
		parent, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: cfg.workspace, ID: prev.ParentIssueID})
		if err != nil {
			return errors.New("cannot verify parent issue")
		}
		root = parent
	}
	source, managed := cfg.productSource(ctx, h.Queries, root)
	if productIssue(root) && !managed {
		return errors.New("the product assignment has expired")
	}
	if !managed {
		return nil
	}
	d, coordinating := discussionOf(root)
	if coordinating && (reparented || touched || prev.ParentIssueID.Valid || d.Version != source.Version || source.paused()) {
		return errors.New("use the current collaboration and its product tasks")
	}
	product, assigned := cfg.products[params.ProjectID]
	if !isMachineCredentialActor(r) && !middleware.IsPersonalAccessToken(ctx) {
		if coordinating && moving && params.Status.String != "in_progress" && params.Status.String != "cancelled" {
			if prev.Status != "in_review" || params.Status.String != "done" || !d.Report.Valid || cfg.checkDeliveries(ctx, h.Queries, root, d) != nil {
				return errors.New("review all deliveries and the lead's report before accepting")
			}
		}
		if moving && params.Status.String == "in_progress" && !prev.ParentIssueID.Valid {
			if len(cfg.products) > 0 && (!assigned || product.Lead != params.AssigneeID || params.AssigneeType.String != "agent") {
				return errors.New("select a product and use its current lead")
			}
			if source.paused() {
				return errors.New("review the changed source before starting work")
			}
			if r.Header.Get("X-Workbench-Request") == "1" && (!h.workbenchOwnerAction(r) || !params.ExpectedRevision.Valid || hand == nil ||
				params.AssigneeType.String != "agent" || hand.project.LeadType.String != "agent" || hand.project.LeadID != params.AssigneeID) {
				return errors.New("check the version and the project's product lead before handing off")
			}
		}
		if !prev.ParentIssueID.Valid && moving && issuestatus.Category(ctx, h.Queries, prev.WorkspaceID, params.Status.String) == issuestatus.CategoryDone {
			if !h.hasWorkbenchAccess(r) || source.changed() {
				return errors.New("the owner must review this version before acceptance")
			}
			if !params.ExpectedRevision.Valid {
				params.ExpectedRevision = pgtype.Int8{Int64: prev.Revision, Valid: true}
			}
		}
		return nil
	}
	// A reply to the owner's review can initiate rework, never acceptance.
	if statusOnly && !coordinating && !touched && !reparented && !source.paused() && assigned &&
		h.ownerReviewReturn(r, prev, run, hand, product.Lead) {
		params.ExpectedRevision = pgtype.Int8{Int64: prev.Revision, Valid: true}
		return nil
	}
	if !cfg.currentRun(r, prev, run) || touched || reparented {
		return errors.New("use the current assignee's run and the configured handoff")
	}
	if source.paused() {
		return errors.New("the owner must review the changed source first")
	}
	def, _, err := issueworkflow.ForProject(ctx, h.Queries, cfg.workspace, prev.ProjectID)
	if err != nil || def == nil {
		return errors.New("no project workflow for this request")
	}
	step, found := def.Step(prev.Status)
	target := params.Status.String
	if !found || (target != step.NextStatusKey && target != step.BackStatusKey) {
		return errors.New("use the published next or return step")
	}
	terminal := issuestatus.Category(ctx, h.Queries, prev.WorkspaceID, target) == issuestatus.CategoryDone
	if terminal && !prev.ParentIssueID.Valid {
		return errors.New("only the owner can accept the main request")
	}
	if terminal && (root.AssigneeType.String != "agent" || root.AssigneeID != run.AgentID || root.Status != "in_progress" || prev.ProjectID != root.ProjectID) {
		return errors.New("only the product lead can complete a design review")
	}
	if !terminal && hand == nil {
		return errors.New("the target step needs an available handler")
	}
	if coordinating && target == step.NextStatusKey {
		team, err := h.discussionProducts(r)
		if err != nil || !d.accepts(team) {
			return errors.New("check access to the participating products")
		}
		if d.Phase != "reported" || !d.Report.Valid {
			return errors.New("consolidate the product results on the main request first")
		}
		if err := cfg.checkDeliveries(ctx, h.Queries, root, d); err != nil {
			return err
		}
	}
	decision, decided := cfg.productDecision(root, source)
	if len(cfg.products) > 0 && !coordinating {
		if !assigned {
			return errors.New("select a product before handing off")
		}
		if prev.ParentIssueID.Valid && (!decided || decision.Frame == "" || scopeText(prev) != scopeText(root) || root.AssigneeID != product.Lead || prev.ProjectID != root.ProjectID) {
			return errors.New("check the product and edition against the latest parent decision")
		}
		if prev.ParentIssueID.Valid && target == step.NextStatusKey {
			if _, _, _, ok := cfg.authorizedDesign(root, source); !ok {
				return errors.New("verify the current edition and approved draft page before submitting a design")
			}
		}
		if !prev.ParentIssueID.Valid && target == step.NextStatusKey && (!decided || (prev.Status == "in_progress" && run.AgentID != product.Lead)) {
			return errors.New("the product lead must record this version's edition and rationale before handoff")
		}
	}
	if !prev.ParentIssueID.Valid && target == step.NextStatusKey && !coordinating {
		if err := h.checkProductReviews(ctx, h.Queries, prev, decision); err != nil {
			return err
		}
	}
	// A concurrent update must invalidate this decision, including during a
	// batch move. Keep stricter preconditions supplied by the caller.
	if !params.ExpectedRevision.Valid {
		params.ExpectedRevision = pgtype.Int8{Int64: prev.Revision, Valid: true}
	}
	return nil
}

// A completed branch can be returned to the same PM by the lead. Reusing the
// native issue keeps its history and starts a new design review round.
func (h *Handler) checkProductTransition(r *http.Request, branch db.Issue, params *db.UpdateIssueParams, reassigned bool, hand *workflowHandoff) error {
	cfg := h.Workbench
	if reassigned || branch.Status != "done" || params.Status.String != "in_progress" || hand == nil ||
		params.AssigneeType.String != "agent" || params.AssigneeID != cfg.products[branch.ProjectID].Lead {
		return errors.New("return the reviewed result with issue collaborate deliver")
	}
	ctx := r.Context()
	root, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: cfg.workspace, ID: branch.ParentIssueID})
	source, ok := cfg.productSource(ctx, h.Queries, branch)
	if err != nil || !ok || source.paused() || !cfg.currentRun(r, root, h.agentRunOnIssue(r, "agent", root)) {
		return errors.New("only the current lead may return a product assignment")
	}
	if !params.ExpectedRevision.Valid {
		params.ExpectedRevision = pgtype.Int8{Int64: branch.Revision, Valid: true}
	}
	return nil
}

// Only the director or the product lead handling the owner's current feedback
// can return a single-product request. Do not relax currentRun: it also guards
// source access, draft grants, delegation and final delivery.
func (h *Handler) ownerReviewReturn(r *http.Request, issue db.Issue, run *db.AgentTaskQueue, hand *workflowHandoff, lead pgtype.UUID) bool {
	cfg := h.Workbench
	if issue.ParentIssueID.Valid || (issue.Status != "in_review" && issue.Status != "done") || issue.AssigneeType.String != "member" || issue.AssigneeID != cfg.owner ||
		hand == nil || hand.step.StatusKey != "in_progress" || hand.step.Handler.Type != issueworkflow.HandlerAgent ||
		hand.step.Handler.ID != uuidToString(lead) || hand.project.LeadID != lead || hand.project.LeadType.String != "agent" ||
		hand.project.ArchivedAt.Valid || hand.project.Visibility != "private" || !lead.Valid {
		return false
	}
	// A missing deliverable reported after acceptance follows the same
	// return route as feedback during review. Never reopen a child.
	review, ok := hand.def.Step("in_review")
	if !ok || (issue.Status == "done" && review.NextStatusKey != "done") || review.BackStatusKey != hand.step.StatusKey || review.Handler.Type != "member" || review.Handler.ID != uuidToString(cfg.owner) {
		return false
	}
	if run == nil || run.IssueID != issue.ID || run.Status != "running" || run.WorkflowStep.String != issue.Status ||
		!run.TriggerCommentID.Valid || run.OriginatorUserID != cfg.owner ||
		(run.AgentID != lead && run.AgentID != cfg.director) || r.Header.Get("X-Actor-Source") != "task_token" ||
		r.Header.Get("X-Agent-ID") != uuidToString(run.AgentID) {
		return false
	}
	// A director can also hand the owner's message directly to the PM.
	// Check the actual parent and originating run, not quoted instructions.
	trigger := run.TriggerCommentID
	if run.OriginatorSource.String == "delegation" && run.AgentID == lead {
		var parent pgtype.UUID
		err := h.DB.QueryRow(r.Context(), `
			SELECT c.parent_id FROM comment c JOIN agent_task_queue t ON t.id=c.source_task_id
			WHERE c.id=$1 AND c.workspace_id=$2 AND c.issue_id=$3 AND c.author_type='agent'
			AND c.author_id=$4 AND c.deleted_at IS NULL AND c.updated_at <= $5
			AND t.issue_id=c.issue_id AND t.agent_id=c.author_id AND t.originator_user_id=$6
			AND t.trigger_comment_id=c.parent_id AND t.originator_source='direct_human'`,
			trigger, cfg.workspace, issue.ID, cfg.director, run.CreatedAt, cfg.owner).Scan(&parent)
		if err != nil || !parent.Valid {
			return false
		}
		trigger = parent
	} else if run.OriginatorSource.String != "direct_human" {
		return false
	}
	// A previous round's comment, unrelated reply, later correction or deleted
	// trigger cannot be replayed as a new request for changes.
	var current bool
	err := h.DB.QueryRow(r.Context(), `
		WITH latest AS (
			SELECT * FROM comment WHERE workspace_id=$1 AND issue_id=$2 AND author_type='member'
			AND author_id=$3 AND deleted_at IS NULL ORDER BY created_at DESC,id DESC LIMIT 1
		)
		SELECT EXISTS (SELECT 1 FROM latest c WHERE c.id=$4 AND c.type='comment'
			AND c.source_task_id IS NULL AND c.via_plugin_id IS NULL AND c.actor_source IS NULL
			AND c.updated_at <= $5 AND c.created_at > (
				SELECT created_at FROM activity_log WHERE workspace_id=$1 AND issue_id=$2
				AND action='status_changed' ORDER BY created_at DESC,id DESC LIMIT 1
			))`, cfg.workspace, issue.ID, cfg.owner, trigger, run.CreatedAt).Scan(&current)
	return err == nil && current
}
