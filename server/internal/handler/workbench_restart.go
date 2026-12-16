package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func workbenchStatus(issue db.Issue, status string) db.UpdateIssueParams {
	return db.UpdateIssueParams{
		ID: issue.ID, AssigneeType: issue.AssigneeType, AssigneeID: issue.AssigneeID,
		StartDate: issue.StartDate, DueDate: issue.DueDate, ProjectID: issue.ProjectID,
		ParentIssueID: issue.ParentIssueID, Stage: issue.Stage,
		Status: pgtype.Text{String: status, Valid: true}, ExpectedRevision: pgtype.Int8{Int64: issue.Revision, Valid: true},
	}
}

// Acknowledging an upstream change is read-only with respect to the team's
// work. Starting over requires a separate owner action at the new version.
// Close only unfinished, version-bound product and design tasks. Preserve
// the discussion and completed results as native issue history.
func (h *Handler) restartDiscussion(w http.ResponseWriter, r *http.Request, a *collaborationAccess, in collaborationRequest) {
	if a.issue.ID != a.root.ID || a.source.paused() || a.source.Version != in.Version || a.root.Revision != in.Revision || !a.discussion.Thread.Valid || a.discussion.Version >= in.Version {
		writeError(w, 409, "review the new source version before restarting")
		return
	}
	ctx, cfg := r.Context(), h.Workbench
	var closed []db.Issue
	var cancelled []db.AgentTaskQueue
	result, err := wakeupWrite(h, r, func(q *db.Queries) (db.Issue, error) {
		root, err := q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{WorkspaceID: cfg.workspace, ID: a.root.ID})
		if err != nil || root.Revision != in.Revision {
			return root, errors.New("request changed")
		}
		children, err := q.ListChildIssues(ctx, root.ID)
		if err != nil {
			return root, err
		}
		for _, branch := range children {
			if !cfg.matchesBranch(root, branch, a.discussion) || branch.Status == "done" || branch.Status == "cancelled" {
				continue
			}
			designs, err := q.ListChildIssues(ctx, branch.ID)
			if err != nil {
				return root, err
			}
			for _, row := range append(designs, branch) {
				if row.Status == "done" || row.Status == "cancelled" {
					continue
				}
				if row.WorkspaceID != cfg.workspace || row.ProjectID != branch.ProjectID || (row.ID != branch.ID && (scopeText(row) == "" || scopeText(row) != scopeText(branch))) {
					return root, errors.New("check the active designs before restarting")
				}
				updated, stopped, err := updateIssueStoppingWakeups(ctx, q, workbenchStatus(row, "cancelled"))
				if err != nil {
					return root, err
				}
				closed = append(closed, updated)
				cancelled = append(cancelled, stopped...)
			}
		}
		for _, issue := range append(closed, root) {
			stopped, err := q.CancelAgentTasksByIssue(ctx, issue.ID)
			if err != nil {
				return root, err
			}
			cancelled = append(cancelled, stopped...)
		}
		if err := service.SettleTerminalTaskState(ctx, q, cancelled...); err != nil {
			return root, err
		}
		return cfg.resetDiscussion(ctx, q, root)
	})
	if err != nil {
		writeError(w, 409, "reload the request before restarting")
		return
	}
	h.broadcastCancelledWakeups(ctx, cfg.workspace, cancelled)
	prefix := h.getIssuePrefix(ctx, cfg.workspace)
	for _, row := range append(closed, result) {
		h.publish(protocol.EventIssueUpdated, uuidToString(cfg.workspace), "member", uuidToString(cfg.owner), map[string]any{"issue": issueToResponse(row, prefix)})
	}
	// An explicit owner restart queues a handoff when a child wakeup has
	// not already queued one (e.g. the preceding state was already closed).
	if len(closed) > 0 {
		h.processChildEvents(ctx, result.ID)
	}
	active, err := h.Queries.HasActiveTaskForIssueAndAgent(ctx, db.HasActiveTaskForIssueAndAgentParams{IssueID: result.ID, AgentID: result.AssigneeID})
	if err == nil && !active {
		_, err = h.TaskService.EnqueueTaskForIssueByActor(ctx, result, cfg.owner)
	}
	writeJSON(w, 200, map[string]any{"acknowledged": true, "resumed": err == nil || errors.Is(err, service.ErrDuplicatePendingTask)})
}

func (cfg *PersonalWorkbench) resetDiscussion(ctx context.Context, q *db.Queries, root db.Issue) (db.Issue, error) {
	for _, key := range []string{discussionKey, scopeKey, draftKey} {
		if _, found := parseIssueMetadata(root.Metadata)[key]; !found {
			continue
		}
		deleted, err := q.DeleteIssueMetadataKey(ctx, db.DeleteIssueMetadataKeyParams{ID: root.ID, WorkspaceID: cfg.workspace, Key: key})
		if err != nil {
			return root, err
		}
		root.Revision = deleted.Revision
	}
	params := workbenchStatus(root, "in_progress")
	params.AssigneeType, params.AssigneeID = pgtype.Text{String: "agent", Valid: true}, cfg.products[root.ProjectID].Lead
	return q.UpdateIssue(ctx, params)
}
