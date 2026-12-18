package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Only the main request owns workbench.source. Product issues are namespaced
// by that request's stable ID, its accepted input version and the project.
func productIssueID(root pgtype.UUID, version int64, project string) pgtype.UUID {
	name := fmt.Sprintf("product/%d/%s", version, project)
	return pgtype.UUID{Bytes: uuid.NewSHA1(root.Bytes, []byte(name)), Valid: true}
}

func productIssue(issue db.Issue) bool {
	return issue.ParentIssueID.Valid && parseIssueMetadata(issue.Metadata)[productKey] == uuidToString(issue.ParentIssueID)
}

func (cfg *PersonalWorkbench) matchesBranch(root, branch db.Issue, d workbenchDiscussion) bool {
	project := uuidToString(branch.ProjectID)
	var binding sourceState
	return branch.WorkspaceID == cfg.workspace && branch.ParentIssueID == root.ID && productIssue(branch) &&
		d.executing() && d.Members[project].Agent != "" && d.Members[project].Agent == uuidToString(cfg.products[branch.ProjectID].Lead) &&
		branch.ID == productIssueID(root.ID, d.Version, project) && json.Unmarshal(branch.Metadata, &binding) == nil && binding.Version == d.Version
}

// A copied version or project name cannot grant upstream or design access.
// Re-read the root for every operation, including a design grandchild's run.
func (cfg *PersonalWorkbench) productSource(ctx context.Context, q *db.Queries, issue db.Issue) (sourceState, bool) {
	if !productIssue(issue) {
		return cfg.sourceOf(issue)
	}
	root, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: cfg.workspace, ID: issue.ParentIssueID})
	if err != nil || root.Status != "in_progress" || root.AssigneeType.String != "agent" || root.AssigneeID != cfg.products[root.ProjectID].Lead {
		return sourceState{}, false
	}
	project, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{WorkspaceID: cfg.workspace, ID: root.ProjectID})
	if err != nil || project.ArchivedAt.Valid || project.Visibility != "private" || project.LeadType.String != "agent" || project.LeadID != root.AssigneeID {
		return sourceState{}, false
	}
	hidden, err := projectaccess.ForPrincipals(ctx, q, cfg.workspace, cfg.owner)
	if err != nil || !hidden.CanSeeProject(root.ProjectID) || !hidden.CanSeeProject(issue.ProjectID) {
		return sourceState{}, false
	}
	source, imported := cfg.sourceOf(root)
	d, ok := discussionOf(root)
	return source, imported && ok && source.Version == d.Version && cfg.matchesBranch(root, issue, d)
}

func (h *Handler) checkProductReviews(ctx context.Context, q *db.Queries, issue db.Issue, scope productScope) error {
	children, err := q.ListChildIssues(ctx, issue.ID)
	if err != nil {
		return errors.New("cannot verify child review")
	}
	// A completed design from before the owner returned the request is
	// historical evidence, not approval for the revised deliverable.
	var returned *time.Time
	if scope.Frame != "" {
		var err error
		returned, err = h.lastReviewReturn(ctx, issue)
		if err != nil {
			return errors.New("cannot verify the current review round")
		}
	}
	reviewed := false
	for _, child := range children {
		// Prior input versions remain attached for history only.
		if productIssue(child) {
			continue
		}
		if child.WorkspaceID != issue.WorkspaceID || issuestatus.Category(ctx, q, child.WorkspaceID, child.Status) != issuestatus.CategoryDone {
			return errors.New("all subtasks must pass review before handoff")
		}
		if child.ProjectID == issue.ProjectID && scopeText(child) == scopeText(issue) && child.Status == "done" && (returned == nil || child.CreatedAt.Time.After(*returned)) {
			reviewed = true
		}
	}
	if scope.Frame != "" && !reviewed {
		return errors.New("review a design task for the current edition before handoff")
	}
	return nil
}

func (cfg *PersonalWorkbench) checkDeliveries(ctx context.Context, q *db.Queries, root db.Issue, d workbenchDiscussion) error {
	if !d.executing() || len(d.Members) < 2 {
		return errors.New("the discussion has not produced a release plan")
	}
	for project, member := range d.Members {
		branch, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: productIssueID(root.ID, d.Version, project), WorkspaceID: cfg.workspace})
		if err != nil || !cfg.matchesBranch(root, branch, d) || branch.Status != "done" {
			return errors.New("every participating product must deliver first")
		}
		raw, _ := parseIssueMetadata(branch.Metadata)[deliveryKey].(string)
		id, err := util.ParseUUID(raw)
		if err != nil {
			return errors.New("missing product delivery")
		}
		result, err := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{ID: id, WorkspaceID: cfg.workspace})
		if err != nil || result.IssueID != root.ID || result.ParentID != d.Thread || result.DeletedAt.Valid || result.AuthorType != "agent" || uuidToString(result.AuthorID) != member.Agent || result.ActorSource.String != discussionOrigin || result.ActorSourceLabel.String != "deliver" {
			return errors.New("check the current product delivery in the shared discussion")
		}
	}
	return nil
}

// IssueService commits each native issue and starts the configured assignee.
// A retry after a lost response or a partial fan-out fills only missing slots.
func (h *Handler) launchProducts(r *http.Request, root db.Issue, d workbenchDiscussion, task db.AgentTaskQueue) error {
	ctx, cfg := r.Context(), h.Workbench
	prefix := h.getIssuePrefix(ctx, root.WorkspaceID)
	// Record the open stage before a fast product can finish. A prior
	// version may already have satisfied the same all-children rule.
	defer h.processChildEvents(ctx, root.ID)
	for _, project := range slices.Sorted(maps.Keys(d.Members)) {
		member := d.Members[project]
		projectID, err := util.ParseUUID(project)
		if err != nil {
			return err
		}
		lead := cfg.products[projectID].Lead
		id := productIssueID(root.ID, d.Version, project)
		key := db.GetIssueInWorkspaceParams{ID: id, WorkspaceID: cfg.workspace}
		previous, err := h.Queries.GetIssueInWorkspace(ctx, key)
		if err == nil && cfg.matchesBranch(root, previous, d) {
			// Creation and native on-assign enqueue are separate commits. Only
			// recover the gap when there has never been a task on this issue.
			exists, err := h.Queries.HasTaskForIssue(ctx, previous.ID)
			if err != nil {
				return err
			}
			if !exists && previous.Status == "in_progress" && previous.AssigneeType.String == "agent" && previous.AssigneeID == lead {
				if _, err = h.TaskService.EnqueueTaskForIssue(ctx, previous); err != nil && !errors.Is(err, service.ErrDuplicatePendingTask) {
					return errors.New("check the product assignee and resume the missing assignment")
				}
			}
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return errors.New("verify existing product issue")
		}
		meta := map[string]json.RawMessage{}
		for k, value := range map[string]any{productKey: root.ID, sourceVersion: d.Version, sourceName: parseIssueMetadata(root.Metadata)[sourceName], sourceSpace: parseIssueMetadata(root.Metadata)[sourceSpace]} {
			if value != nil {
				meta[k], _ = json.Marshal(value)
			}
		}
		description := fmt.Sprintf("%s-%d · %s\n\n%s\n\n%s\n\n%s\n\n%s", prefix, root.Number, root.Title, member.Work, d.Consensus, d.Dependencies, d.Acceptance)
		created, err := h.IssueService.Create(ctx, service.IssueCreateParams{
			WorkspaceID: cfg.workspace, ParentIssueID: root.ID, ProjectID: projectID, Status: "in_progress", Priority: root.Priority,
			Title: member.Work, Description: ptrToText(&description), AssigneeType: pgtype.Text{String: "agent", Valid: true}, AssigneeID: lead,
			CreatorType: "agent", CreatorID: task.AgentID, OriginType: pgtype.Text{String: "agent_create", Valid: true}, OriginID: task.ID,
			AllowDuplicate: true, PRAutoCompleteDisabled: true,
		}, service.IssueCreateOpts{ImportID: id, ImportMetadata: meta, ExpectedParentRevision: root.Revision, ActorID: uuidToString(task.AgentID), AnalyticsAgentID: member.Agent,
			BroadcastPayload: func(issue db.Issue, _ []db.Attachment, _ []db.IssueLabel) map[string]any {
				return map[string]any{"issue": issueToResponse(issue, prefix)}
			},
		})
		if err != nil {
			existing, readErr := h.Queries.GetIssueInWorkspace(ctx, key)
			if readErr != nil || !cfg.matchesBranch(root, existing, d) {
				return errors.New("refresh the plan and retry launch to resume missing assignments")
			}
		} else if !created.AssignedTaskID.Valid {
			return errors.New("check the product assignee and its runtime before retrying launch")
		}
	}
	return nil
}

// The product manager posts a result and closes only that manager's product
// issue. The root lock and the identified revision make delivery atomic with
// the result pointer, even if two products finish at once.
func (h *Handler) finishProduct(ctx context.Context, q *db.Queries, issue db.Issue, comment pgtype.UUID, task db.AgentTaskQueue) (db.Issue, []db.AgentTaskQueue, error) {
	branch, err := q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{ID: issue.ID, WorkspaceID: issue.WorkspaceID})
	if err != nil || branch.Revision != issue.Revision || branch.Status != "in_progress" || branch.AssigneeID != task.AgentID {
		return db.Issue{}, nil, errors.New("product issue changed")
	}
	source, valid := h.Workbench.productSource(ctx, q, branch)
	scope, ok := h.Workbench.productDecision(branch, source)
	if !valid || !ok {
		return db.Issue{}, nil, errors.New("record this product's edition and rationale first")
	}
	if err := h.checkProductReviews(ctx, q, branch, scope); err != nil {
		return db.Issue{}, nil, err
	}
	if err := assertIssueStatusStillActive(ctx, q, branch.WorkspaceID, "done"); err != nil {
		return db.Issue{}, nil, err
	}
	value, _ := json.Marshal(comment)
	updated, err := q.SetIssueMetadataKey(ctx, db.SetIssueMetadataKeyParams{ID: branch.ID, WorkspaceID: branch.WorkspaceID, Key: deliveryKey, Value: value})
	if err != nil {
		return db.Issue{}, nil, err
	}
	branch.Revision = updated.Revision
	params := workbenchStatus(branch, "done")
	params.SourceTaskID = task.ID
	return updateIssueStoppingWakeups(ctx, q, params)
}

func (h *Handler) lastReviewReturn(ctx context.Context, issue db.Issue) (*time.Time, error) {
	var returned *time.Time
	err := h.DB.QueryRow(ctx, `SELECT max(created_at) FROM activity_log
			WHERE workspace_id=$1 AND issue_id=$2 AND action='status_changed'
			AND details->>'from' IN ('in_review','done') AND details->>'to'='in_progress'`, issue.WorkspaceID, issue.ID).Scan(&returned)
	return returned, err
}
