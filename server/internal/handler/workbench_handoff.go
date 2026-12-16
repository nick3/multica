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
	source, managed := cfg.sourceOf(parent)
	if !managed {
		if parent.ParentIssueID.Valid {
			root, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: parent.ParentIssueID, WorkspaceID: cfg.workspace})
			if _, imported := cfg.sourceOf(root); err != nil || imported {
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
		decision, ok := cfg.productDecision(parent)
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

// Scope the guard to imported requests and their direct subtasks. An agent
// follows the published project workflow. A model output, stopped run or
// cancelled child cannot substitute for an independent review.
func (h *Handler) checkWorkbenchHandoff(r *http.Request, prev db.Issue, params *db.UpdateIssueParams, run *db.AgentTaskQueue, hand *workflowHandoff, touched bool) error {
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
	if prev.ParentIssueID.Valid {
		parent, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: cfg.workspace, ID: prev.ParentIssueID})
		if err != nil {
			return errors.New("cannot verify parent issue")
		}
		root = parent
	}
	source, managed := cfg.sourceOf(root)
	if !managed {
		return nil
	}
	product, assigned := cfg.products[params.ProjectID]
	if !isMachineCredentialActor(r) && !middleware.IsPersonalAccessToken(ctx) {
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
	decision, decided := cfg.productDecision(root)
	if len(cfg.products) > 0 {
		if !assigned {
			return errors.New("select a product before handing off")
		}
		if prev.ParentIssueID.Valid && (!decided || decision.Frame == "" || scopeText(prev) != scopeText(root) || root.AssigneeID != product.Lead || prev.ProjectID != root.ProjectID) {
			return errors.New("check the product and edition against the latest parent decision")
		}
		if prev.ParentIssueID.Valid && target == step.NextStatusKey {
			if _, _, _, ok := cfg.authorizedDesign(root); !ok {
				return errors.New("verify the current edition and approved draft page before submitting a design")
			}
		}
		if !prev.ParentIssueID.Valid && target == step.NextStatusKey && (!decided || (prev.Status == "in_progress" && run.AgentID != product.Lead)) {
			return errors.New("the product lead must record this version's edition and rationale before handoff")
		}
	}
	if !prev.ParentIssueID.Valid && target == step.NextStatusKey {
		children, err := h.Queries.ListChildIssues(ctx, prev.ID)
		if err != nil {
			return errors.New("cannot verify child review")
		}
		reviewed := false
		for _, child := range children {
			if child.ProjectID == root.ProjectID && scopeText(child) == scopeText(root) && child.Status == "done" {
				reviewed = true
			}
			if child.WorkspaceID != cfg.workspace || issuestatus.Category(ctx, h.Queries, child.WorkspaceID, child.Status) != issuestatus.CategoryDone {
				return errors.New("all subtasks must pass review before handing off the main request")
			}
		}
		if len(cfg.products) > 0 && decision.Frame != "" && !reviewed {
			return errors.New("review a design task for the current edition before handoff")
		}
	}
	// A concurrent update must invalidate this decision, including during a
	// batch move. Keep stricter preconditions supplied by the caller.
	if !params.ExpectedRevision.Valid {
		params.ExpectedRevision = pgtype.Int8{Int64: prev.Revision, Valid: true}
	}
	return nil
}
