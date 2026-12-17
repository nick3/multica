package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type memoryAssignment struct {
	issue   db.Issue
	source  sourceState
	library *productLibrary
	scope   productScope
}

// Never accept a product, source, edition or school from a search request.
// Review tasks inherit the product request. A guest on another product's
// thread can consult only their own general references, during their turn.
func (h *Handler) memoryAssignment(w http.ResponseWriter, r *http.Request, write bool) (memoryAssignment, bool) {
	ctx, cfg := r.Context(), h.Workbench
	var a memoryAssignment
	agent, err := util.ParseUUID(r.Header.Get("X-Agent-ID"))
	if err != nil || cfg == nil || !cfg.hasProductLibrary(cfg.workspace, agent) || !h.FeatureFlags.IsEnabled(ctx, featureflags.PersonalWorkbench, false) || ctxWorkspaceID(ctx) != uuidToString(cfg.workspace) || r.Header.Get("X-Actor-Source") != "task_token" {
		writeError(w, 403, "use the active product assignment")
		return a, false
	}
	issue, source, ok := h.activeProductRequest(r)
	if !ok && !write {
		id, err := util.ParseUUID(r.Header.Get("X-Task-ID"))
		if err == nil {
			task, err := h.Queries.GetAgentTask(ctx, id)
			if err == nil && task.IssueID.Valid && task.AgentID == agent {
				access, valid := h.loadCollaboration(w, r, uuidToString(task.IssueID))
				if !valid {
					return a, false
				}
				project, err := util.ParseUUID(access.project)
				if err == nil && access.root.ID == access.issue.ID && access.root.ProjectID != project && access.root.Status == "in_progress" && access.discussion.Version == access.source.Version && !access.source.paused() && cfg.products[project].Lead == agent {
					return memoryAssignment{issue: access.root, source: access.source, library: cfg.products[project].library}, true
				}
			}
		}
	}
	if !ok || !strings.HasPrefix(source.Key, cfg.organization+"/") || write && !cfg.currentRun(r, issue, h.agentRunOnIssue(r, "agent", issue)) {
		writeError(w, 403, "check the product assignment and its upstream version")
		return a, false
	}
	team, err := h.discussionProducts(r)
	if err != nil || team[uuidToString(issue.ProjectID)].Agent != uuidToString(agent) {
		writeError(w, 403, "check the private project and its lead")
		return a, false
	}
	scope, decided := cfg.productDecision(issue, source)
	if _, coordinating := discussionOf(issue); !decided || coordinating {
		scope = productScope{}
	}
	return memoryAssignment{issue: issue, source: source, library: cfg.products[issue.ProjectID].library, scope: scope}, true
}

func (h *Handler) WorkbenchMemory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	a, ok := h.memoryAssignment(w, r, false)
	if !ok {
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("query"))
	if len(query) > 480 {
		writeError(w, 400, "use a short product question")
		return
	}
	var contextTerms map[string]bool
	if query == "" {
		query = a.issue.Title
		contextTerms = referenceTerms(a.issue.Description.String)
	}
	subject := referenceTerms(query)
	subject[strings.ToLower(query)] = true
	references, stale, err := h.libraryReferences(r.Context(), a.library, a.scope)
	if err != nil {
		writeError(w, 409, "check the private product library")
		return
	}
	history, err := h.productHistory(r, a)
	if err != nil {
		writeError(w, 503, "cannot read prior product assignments")
		return
	}
	result := map[string]any{
		"project_id": a.library.Project, "workspace_doc": a.library.Home, "folder_id": a.library.Folder,
		"issue_id": a.issue.ID, "revision": a.issue.Revision, "version": a.source.Version,
		"edition": a.scope.Edition, "school": a.scope.School,
		"references": relevantReferences(references, subject, contextTerms, 6),
		"prior_work": relevantReferences(history, subject, contextTerms, 4),
	}
	if len(stale) > 0 {
		result["recheck_codes"] = stale
	}
	if lesson, ok := currentLesson(a.issue, a.scope); ok {
		result["current_note"] = lesson
	}
	writeJSON(w, 200, result)
}

// The issue is the journal. Only a handed-off result is searchable. A
// return to the PM or a changed input withdraws it without a sync worker.
func (h *Handler) productHistory(r *http.Request, a memoryAssignment) ([]productReference, error) {
	if a.scope.Edition == "" {
		return nil, nil
	}
	ctx, cfg := r.Context(), h.Workbench
	def, _, err := issueworkflow.ForProject(ctx, h.Queries, cfg.workspace, a.library.Project)
	if err != nil || def == nil {
		return nil, errors.New("missing workflow")
	}
	step, _ := def.Step("in_progress")
	hidden, err := h.hiddenProjects(r, uuidToString(cfg.workspace))
	if err != nil {
		return nil, err
	}
	prefix := h.getIssuePrefix(ctx, cfg.workspace)
	rows, err := h.DB.Query(ctx, `SELECT i.id,i.title,i.number,i.revision,i.status,i.parent_issue_id,i.metadata,
  p.id,p.project_id,p.metadata
 FROM issue i LEFT JOIN issue p ON p.workspace_id=i.workspace_id AND p.id=i.parent_issue_id
  AND NOT(p.project_id=ANY(COALESCE($5::uuid[],'{}')))
 WHERE i.workspace_id=$1 AND i.project_id=$2 AND i.id<>$3 AND i.metadata ? 'workbench.scope'
  AND (i.status IN ('in_review','done') OR (i.status=$4 AND i.assignee_type='agent' AND i.assignee_id=$6))
  AND (i.parent_issue_id IS NULL OR (i.status='done' AND i.metadata ? 'workbench.product' AND p.status<>'cancelled'))
 ORDER BY i.updated_at DESC,i.id`, cfg.workspace, a.library.Project, a.issue.ID, step.NextStatusKey, hidden.Param(), cfg.director)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var refs []productReference
	for rows.Next() {
		issue := db.Issue{WorkspaceID: cfg.workspace, ProjectID: a.library.Project}
		root := db.Issue{WorkspaceID: cfg.workspace}
		if err = rows.Scan(&issue.ID, &issue.Title, &issue.Number, &issue.Revision, &issue.Status, &issue.ParentIssueID, &issue.Metadata, &root.ID, &root.ProjectID, &root.Metadata); err != nil {
			return nil, err
		}
		if !issue.ParentIssueID.Valid {
			root = issue
		}
		source, valid := cfg.sourceOf(root)
		if !valid || source.Key == a.source.Key || !strings.HasPrefix(source.Key, cfg.organization+"/") {
			continue
		}
		d, shared := discussionOf(root)
		if issue.ParentIssueID.Valid {
			if !shared || d.Version != source.Version || !cfg.matchesBranch(root, issue, d) || parseIssueMetadata(issue.Metadata)[deliveryKey] == nil {
				continue
			}
		} else if shared {
			continue
		}
		// Closing a delivered input alone does not invalidate the historical
		// suggestion. Changed or missing sources still require reconciliation.
		if source.Availability == "closed" && issue.Status == "done" {
			source.Availability = "open"
		}
		decision, ok := cfg.productDecision(issue, source)
		if !ok || decision.Edition != a.scope.Edition || decision.School != a.scope.School {
			continue
		}
		ref := productReference{
			Code: fmt.Sprintf("%s-%d", prefix, issue.Number), Title: issue.Title,
			Version: strconv.FormatInt(source.Version, 10), Revision: issue.Revision, Source: source.Key,
			Edition: decision.Edition, School: decision.School, Status: "suggestion", Excerpt: decision.Reason,
		}
		if lesson, ok := currentLesson(issue, decision); ok {
			ref.Excerpt, ref.Pending = lesson.Lesson, lesson.Pending
		}
		refs = append(refs, ref)
	}
	return refs, rows.Err()
}
