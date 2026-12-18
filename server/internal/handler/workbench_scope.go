package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const scopeKey = "workbench.scope"

// Keep a single immutable snapshot on a design task. Its parent may later
// acquire a new source version, product, or product decision.
type productScope struct {
	Project string `json:"project_id"`
	Version int64  `json:"version"`
	Edition string `json:"edition"`
	School  string `json:"school,omitempty"`
	Reason  string `json:"reason"`
	File    string `json:"file,omitempty"`
	Page    string `json:"page,omitempty"`
	Frame   string `json:"frame,omitempty"`
}

func validEdition(edition, school string) bool {
	return edition == "standard" && school == "" || edition == "school" && strings.TrimSpace(school) != "" && len(school) <= 256 && !strings.ContainsAny(school, "\r\n")
}

func scopeText(issue db.Issue) string {
	raw, _ := parseIssueMetadata(issue.Metadata)[scopeKey].(string)
	return raw
}

// Source names are never routing keys. For an explicitly school-specific
// decision, catch a different named school before matching any design file.
func (cfg *PersonalWorkbench) schoolMatches(root db.Issue, scope productScope) bool {
	if scope.Edition != "school" {
		return true
	}
	name, _ := parseIssueMetadata(root.Metadata)[sourceName].(string)
	name, _, _ = strings.Cut(name, "（")
	name, _, _ = strings.Cut(name, "(")
	name = strings.TrimSpace(name)
	if name == "" || name == scope.School {
		return true
	}
	for _, suffix := range []string{"大学", "学院", "学校", "中学", "小学"} {
		if strings.HasSuffix(name, suffix) {
			return false
		}
	}
	for _, product := range cfg.products {
		for _, d := range product.Designs {
			if d.School == name {
				return false
			}
		}
	}
	return true
}

// Known pages constrain the product, edition and school. Authorization
// for a previously unseen page is a separate policy decision.
func (cfg *PersonalWorkbench) matchesDesign(s productScope, page string, draft bool) bool {
	for id, product := range cfg.products {
		for _, d := range product.Designs {
			if d.File != s.File {
				continue
			}
			if uuidToString(id) != s.Project {
				return false
			}
			if d.Page == page && (draft || s.Edition != d.Edition || s.School != d.School) {
				return false
			}
		}
	}
	return true
}

func (cfg *PersonalWorkbench) productDecision(root db.Issue, source sourceState) (productScope, bool) {
	var s productScope
	if source.Key == "" || source.paused() || json.Unmarshal([]byte(scopeText(root)), &s) != nil || s.Project != uuidToString(root.ProjectID) || s.Version != source.Version || !validEdition(s.Edition, s.School) || s.Reason == "" {
		return productScope{}, false
	}
	return s, cfg.schoolMatches(root, s) && (s.File == "" || cfg.matchesDesign(s, s.Page, false))
}

// Only the live product lead on the request or on its independent review
// can read the corresponding upstream assignment. No caller-supplied source.
func (h *Handler) activeProductRequest(r *http.Request) (db.Issue, sourceState, bool) {
	cfg := h.Workbench
	ctx := r.Context()
	id, err := util.ParseUUID(r.Header.Get("X-Task-ID"))
	if err != nil || cfg == nil || ctxWorkspaceID(ctx) != uuidToString(cfg.workspace) || r.Header.Get("X-Actor-Source") != "task_token" {
		return db.Issue{}, sourceState{}, false
	}
	task, err := h.Queries.GetAgentTask(ctx, id)
	if err != nil || !task.IssueID.Valid {
		return db.Issue{}, sourceState{}, false
	}
	current, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: task.IssueID, WorkspaceID: cfg.workspace})
	if err != nil || !cfg.currentRun(r, current, &task) || cfg.products[current.ProjectID].Lead != task.AgentID {
		return db.Issue{}, sourceState{}, false
	}
	def, project, err := issueworkflow.ForProject(ctx, h.Queries, cfg.workspace, current.ProjectID)
	if err != nil || def == nil || project.ArchivedAt.Valid || project.Visibility != "private" || project.LeadType.String != "agent" || project.LeadID != task.AgentID {
		return db.Issue{}, sourceState{}, false
	}
	step, ok := def.Step(current.Status)
	if !ok || step.Handler.Type != issueworkflow.HandlerAgent || step.Handler.ID != uuidToString(task.AgentID) {
		return db.Issue{}, sourceState{}, false
	}
	root := current
	if current.ParentIssueID.Valid && !productIssue(current) {
		root, err = h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: current.ParentIssueID, WorkspaceID: cfg.workspace})
		if err != nil || root.ProjectID != current.ProjectID || step.NextStatusKey != "done" || scopeText(current) == "" || scopeText(current) != scopeText(root) {
			return db.Issue{}, sourceState{}, false
		}
	}
	source, ok := cfg.productSource(ctx, h.Queries, root)
	return root, source, ok && !source.paused() && root.Status == "in_progress" && root.AssigneeType.String == "agent" && root.AssigneeID == task.AgentID
}

func (h *Handler) WorkbenchAssignment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	root, source, ok := h.activeProductRequest(r)
	if !ok {
		writeError(w, 403, "need the current product assignment")
		return
	}
	if !h.requireProjectVisible(w, r, uuidToString(root.WorkspaceID), root.ProjectID, 404, "project not found") {
		return
	}
	org, item, ok := strings.Cut(source.Key, "/")
	if !ok || org != h.Workbench.organization {
		writeError(w, 403, "check the source organization")
		return
	}
	writeJSON(w, 200, map[string]any{"project_id": root.ProjectID, "organization": org, "space": source.Space, "item": item, "version": source.Version})
}

type productDecisionRequest struct {
	ID       string `json:"id"`
	Version  int64  `json:"version"`
	Revision int64  `json:"revision"`
	Edition  string `json:"edition"`
	School   string `json:"school"`
	Reason   string `json:"reason"`
	Page     string `json:"page"`
	Frame    string `json:"frame"`
}

func (in productDecisionRequest) decision(project pgtype.UUID) (productScope, bool) {
	scope := productScope{Project: uuidToString(project), Version: in.Version, Edition: in.Edition, School: strings.TrimSpace(in.School), Reason: strings.TrimSpace(in.Reason)}
	if !validEdition(scope.Edition, scope.School) || scope.Reason == "" || len(scope.Reason) > 2400 || in.Version <= 0 || in.Revision <= 0 {
		return scope, false
	}
	if in.Page == "" && in.Frame == "" {
		return scope, true
	}
	file, page, ok := draftTarget(in.Page)
	other, frame, valid := draftTarget(in.Frame)
	scope.File, scope.Page, scope.Frame = file, page, frame
	return scope, ok && valid && file == other && page != frame
}

func (h *Handler) SetWorkbenchScope(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in productDecisionRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF || in.ID == "" {
		writeError(w, 400, "invalid product decision")
		return
	}
	root, _, ok := h.activeProductRequest(r)
	if !ok {
		writeError(w, 403, "only the assigned product lead can decide scope")
		return
	}
	issue, ok := h.loadIssueForUser(w, r, in.ID)
	if !ok {
		return
	}
	if root.ID != issue.ID || !h.Workbench.currentRun(r, root, h.agentRunOnIssue(r, "agent", root)) {
		writeError(w, 403, "decide scope from the parent request")
		return
	}
	scope, ok := in.decision(root.ProjectID)
	if !ok {
		writeError(w, 400, "provide an edition, school for custom work, rationale, and matching source page and frame links for UI work")
		return
	}
	if !h.Workbench.schoolMatches(root, scope) || (scope.File != "" && !h.Workbench.matchesDesign(scope, scope.Page, false)) {
		writeError(w, 409, "the registered design page belongs to another product, school or edition")
		return
	}
	raw, _ := json.Marshal(scope)
	ctx := r.Context()
	result, err := wakeupWrite(h, r, func(q *db.Queries) (db.Issue, error) {
		row, err := q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{ID: root.ID, WorkspaceID: root.WorkspaceID})
		if err != nil {
			return row, err
		}
		source, ok := h.Workbench.productSource(ctx, q, row)
		_, coordinating := discussionOf(row)
		if !ok || coordinating || source.paused() || source.Version != in.Version || row.ProjectID != root.ProjectID || row.AssigneeID != root.AssigneeID || row.AssigneeType.String != "agent" || row.Status != "in_progress" {
			return row, errors.New("request changed")
		}
		grant, policy := h.Workbench.automaticGrant(row, scope)
		meta := parseIssueMetadata(row.Metadata)
		if scopeText(row) == string(raw) {
			// Allow a retry after enabling automatic copies, without replacing
			// an explicit destination or restoring revoked access.
			if grant == "" || meta[draftKey] != nil || meta[draftPolicyKey] != nil || row.Revision != in.Revision {
				return row, nil
			}
			if err := saveDraftGrant(ctx, q, row, grant, policy); err != nil {
				return row, err
			}
			return q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: row.ID, WorkspaceID: row.WorkspaceID})
		}
		if row.Revision != in.Revision {
			return row, errors.New("stale decision")
		}
		children, err := q.ListChildIssues(ctx, row.ID)
		if err != nil {
			return row, err
		}
		for _, child := range children {
			if child.Status != "done" && child.Status != "cancelled" {
				return row, errors.New("design is still active")
			}
		}
		// Persist the exact grant with the scope in the same transaction.
		// The board, the designer and the review gate see the same version.
		if meta[draftPolicyKey] == "revoked" {
			grant, policy = "", "revoked"
		}
		if err := saveDraftGrant(ctx, q, row, grant, policy); err != nil {
			return row, err
		}
		value, _ := json.Marshal(string(raw))
		if _, err = q.SetIssueMetadataKey(ctx, db.SetIssueMetadataKeyParams{ID: row.ID, WorkspaceID: row.WorkspaceID, Key: scopeKey, Value: value}); err != nil {
			return row, err
		}
		return q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: row.ID, WorkspaceID: row.WorkspaceID})
	})
	if err != nil {
		writeError(w, 409, "check the latest request version and active design tasks before changing scope")
		return
	}
	ws := uuidToString(result.WorkspaceID)
	actor, id := h.resolveActor(r, requestUserID(r), ws)
	h.publish(protocol.EventIssueUpdated, ws, actor, id, map[string]any{"issue": issueToResponse(result, h.getIssuePrefix(ctx, result.WorkspaceID))})
	writeJSON(w, 200, map[string]any{"revision": result.Revision, "scope": scope})
}
