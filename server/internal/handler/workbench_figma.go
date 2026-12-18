package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/multica-ai/multica/server/internal/issueworkflow"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const draftKey = "workbench.draft"
const draftPolicyKey = "workbench.draft_policy"
const registeredCopy = "registered"

const scopedCopy = "scoped"

// The product lead binds one page and frame for the current source version.
// Configured product, school and edition boundaries apply in both modes.
// Recompute the grant on every use, including after a policy change.
func (cfg *PersonalWorkbench) automaticGrant(issue db.Issue, scope productScope) (string, string) {
	product, exists := cfg.products[issue.ProjectID]
	if !exists || (cfg.autoCopy != registeredCopy && cfg.autoCopy != scopedCopy) ||
		scope.Project != uuidToString(issue.ProjectID) || scope.Version <= 0 ||
		!filePathRE.MatchString("/design/"+scope.File) || strings.Contains(scope.File, "/") ||
		!pageIDRE.MatchString(scope.Frame) || !pageIDRE.MatchString(scope.Page) || scope.Frame == scope.Page ||
		!validEdition(scope.Edition, scope.School) || !cfg.schoolMatches(issue, scope) || !cfg.matchesDesign(scope, scope.Page, false) {
		return "", ""
	}
	grant := fmt.Sprintf("%d/%s/%s/copy/%s", scope.Version, scope.File, scope.Page, scope.Frame)
	for _, d := range product.Designs {
		if d.File == scope.File && d.Page == scope.Page {
			return grant, registeredCopy
		}
	}
	if cfg.autoCopy == scopedCopy {
		return grant, scopedCopy
	}
	return "", ""
}

var filePathRE = regexp.MustCompile(`^/design/([a-zA-Z0-9_-]{8,80})(?:/[^/]*)?/?$`)
var pageIDRE = regexp.MustCompile(`^[0-9]{1,15}:[0-9]{1,15}$`)

func draftTarget(link string) (string, string, bool) {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || (u.Host != "www.figma.com" && u.Host != "figma.com") || u.User != nil {
		return "", "", false
	}
	parts := filePathRE.FindStringSubmatch(u.Path)
	pages := u.Query()["node-id"]
	if len(parts) != 2 || len(pages) != 1 {
		return "", "", false
	}
	page := strings.ReplaceAll(pages[0], "-", ":")
	return parts[1], page, pageIDRE.MatchString(page)
}

// Persist the grant and its provenance under the same issue lock. Avoid
// no-op updates: a revision change also wakes a waiting designer.
func saveDraftGrant(ctx context.Context, q *db.Queries, row db.Issue, grant, policy string) error {
	meta := parseIssueMetadata(row.Metadata)
	for _, field := range []struct{ key, value string }{{draftKey, grant}, {draftPolicyKey, policy}} {
		var err error
		if field.value == "" {
			if meta[field.key] == nil {
				continue
			}
			_, err = q.DeleteIssueMetadataKey(ctx, db.DeleteIssueMetadataKeyParams{ID: row.ID, WorkspaceID: row.WorkspaceID, Key: field.key})
		} else if meta[field.key] != field.value {
			raw, _ := json.Marshal(field.value)
			_, err = q.SetIssueMetadataKey(ctx, db.SetIssueMetadataKeyParams{ID: row.ID, WorkspaceID: row.WorkspaceID, Key: field.key, Value: raw})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Only the owner can override or revoke a draft grant. Revocation survives
// scope edits so that a lead cannot re-enable access by changing a reason.
func (h *Handler) SetWorkbenchDraft(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.workbenchOwnerAction(r) {
		writeError(w, 403, "use the owner's workbench")
		return
	}
	var req struct {
		ID       string  `json:"id"`
		Revision int64   `json:"revision"`
		Link     *string `json:"link"`
		Scope    string  `json:"scope"`
		SamePage bool    `json:"same_page"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req) != nil || req.Link == nil {
		writeError(w, 400, "missing draft link")
		return
	}
	link := strings.TrimSpace(*req.Link)
	file, page, valid := draftTarget(link)
	if (link != "" && !valid) || (req.SamePage && (link == "" || len(h.Workbench.products) == 0)) {
		writeError(w, 400, "expected a Figma design page link")
		return
	}
	issue, ok := h.loadIssueForUser(w, r, req.ID)
	if !ok {
		return
	}
	ctx := r.Context()
	result, err := wakeupWrite(h, r, func(q *db.Queries) (db.Issue, error) {
		row, err := q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{ID: issue.ID, WorkspaceID: h.Workbench.workspace})
		if err != nil {
			return row, err
		}
		source, managed := h.Workbench.productSource(ctx, q, row)
		_, coordinating := discussionOf(row)
		if !managed || row.Revision != req.Revision || (link != "" && (coordinating || source.paused() || row.Status == "done" || row.Status == "cancelled")) {
			return row, errors.New("stale draft target")
		}
		key := strconv.FormatInt(source.Version, 10) + "/" + file + "/" + page
		if link != "" && len(h.Workbench.products) > 0 {
			decision, ok := h.Workbench.productDecision(row, source)
			if !ok || decision.File != file || decision.Frame == page || req.Scope != scopeText(row) || req.SamePage != (decision.Page == page) || (!req.SamePage && !h.Workbench.matchesDesign(decision, page, true)) {
				return row, errors.New("wrong product, edition, school or draft page")
			}
			if req.SamePage {
				if !pageIDRE.MatchString(decision.Frame) {
					return row, errors.New("missing source frame")
				}
				key += "/copy/" + decision.Frame
			}
		}
		policy := ""
		if link == "" {
			key, policy = "", "revoked"
		}
		if err := saveDraftGrant(ctx, q, row, key, policy); err != nil {
			return row, err
		}
		return q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: row.ID, WorkspaceID: row.WorkspaceID})
	})
	if err != nil {
		writeError(w, 409, "reload the request before changing the draft target")
		return
	}
	ws := uuidToString(result.WorkspaceID)
	h.publish(protocol.EventIssueUpdated, ws, "member", requestUserID(r), map[string]any{"issue": issueToResponse(result, h.getIssuePrefix(ctx, result.WorkspaceID))})
	resumed := false
	if link != "" && result.Revision != req.Revision && h.TaskService != nil {
		resumed = h.resumeDesignAfterGrant(r, result)
	}
	writeJSON(w, 200, map[string]bool{"acknowledged": true, "resumed": resumed})
}

// Resolve both the destination and the idempotency namespace from the active
// design run. No file, page, issue or owner is accepted from a model here.
func (h *Handler) WorkbenchDraft(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	deny := func() {
		writeError(w, 403, "need an active design assignment and a draft grant for this version")
	}
	cfg := h.Workbench
	ctx := r.Context()
	id, err := util.ParseUUID(r.Header.Get("X-Task-ID"))
	if err != nil || cfg == nil || ctxWorkspaceID(ctx) != uuidToString(cfg.workspace) || r.Header.Get("X-Actor-Source") != "task_token" {
		deny()
		return
	}
	task, err := h.Queries.GetAgentTask(ctx, id)
	if err != nil || !task.IssueID.Valid {
		deny()
		return
	}
	child, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: task.IssueID, WorkspaceID: cfg.workspace})
	if err != nil || !child.ParentIssueID.Valid || !cfg.currentRun(r, child, &task) {
		deny()
		return
	}
	root, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: child.ParentIssueID, WorkspaceID: cfg.workspace})
	source, managed := cfg.productSource(ctx, h.Queries, root)
	if err != nil || !managed || source.paused() || root.ProjectID != child.ProjectID || root.Status != "in_progress" || root.AssigneeType.String != "agent" || root.AssigneeID == child.AssigneeID {
		deny()
		return
	}
	if !h.requireProjectVisible(w, r, uuidToString(cfg.workspace), root.ProjectID, 404, "project not found") {
		return
	}
	def, proj, err := issueworkflow.ForProject(ctx, h.Queries, cfg.workspace, root.ProjectID)
	if err != nil || def == nil || proj.Visibility != "private" || proj.ArchivedAt.Valid || proj.LeadType.String != "agent" || root.AssigneeID != proj.LeadID {
		deny()
		return
	}
	step, _ := def.Step(child.Status)
	review, _ := def.Step(step.NextStatusKey)
	if step.Handler.Type != issueworkflow.HandlerAgent || step.Handler.ID != uuidToString(task.AgentID) || review.Handler.ID != uuidToString(root.AssigneeID) || review.BackStatusKey != step.StatusKey {
		deny()
		return
	}
	file, page, decision, ok := cfg.authorizedDesign(root, source)
	if !ok {
		deny()
		return
	}
	grant := map[string]any{"file": file, "page": page, "issue": child.ID, "version": source.Version, "revision": child.Revision}
	if len(cfg.products) > 0 {
		if cfg.products[root.ProjectID].Lead != root.AssigneeID || scopeText(root) != scopeText(child) {
			deny()
			return
		}
		grant["source_page"], grant["source_frame"] = decision.Page, decision.Frame
		grant["same_page"] = decision.Page == page
		grant["identifier"] = fmt.Sprintf("%s-%d", h.getIssuePrefix(ctx, cfg.workspace), child.Number)
		grant["edition"], grant["school"] = decision.Edition, decision.School
	}
	writeJSON(w, 200, grant)
}

func (cfg *PersonalWorkbench) authorizedDesign(root db.Issue, source sourceState) (string, string, productScope, bool) {
	meta := parseIssueMetadata(root.Metadata)
	grant, _ := meta[draftKey].(string)
	if policy, exists := meta[draftPolicyKey]; exists {
		decision, ok := cfg.productDecision(root, source)
		if !ok || (policy != registeredCopy && policy != scopedCopy) || grant == "" {
			return "", "", productScope{}, false
		}
		if expected, _ := cfg.automaticGrant(root, decision); grant != expected {
			return "", "", productScope{}, false
		}
		return decision.File, decision.Page, decision, true
	}
	parts := strings.Split(grant, "/")
	if source.Key == "" || source.paused() || (len(parts) != 3 && len(parts) != 5) || parts[0] != strconv.FormatInt(source.Version, 10) || !pageIDRE.MatchString(parts[2]) {
		return "", "", productScope{}, false
	}
	if len(cfg.products) == 0 && len(parts) == 3 {
		return parts[1], parts[2], productScope{}, true
	}
	decision, ok := cfg.productDecision(root, source)
	if !ok || decision.File != parts[1] || decision.Frame == parts[2] {
		return "", "", productScope{}, false
	}
	if len(parts) == 5 {
		if parts[3] != "copy" || decision.Page != parts[2] || decision.Frame != parts[4] || !pageIDRE.MatchString(decision.Frame) {
			return "", "", productScope{}, false
		}
	} else if decision.Page == parts[2] || !cfg.matchesDesign(decision, parts[2], true) {
		return "", "", productScope{}, false
	}
	return parts[1], parts[2], decision, true
}

// Let the lead inspect the authorized source file for this assignment
// without adding that file to any agent's permanent access list.
func (h *Handler) WorkbenchDesignFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	root, source, ok := h.activeProductRequest(r)
	if !ok {
		writeError(w, 403, "need the current product assignment")
		return
	}
	if !h.requireProjectVisible(w, r, uuidToString(root.WorkspaceID), root.ProjectID, 404, "project not found") {
		return
	}
	file, _, _, ok := h.Workbench.authorizedDesign(root, source)
	if !ok {
		writeError(w, 403, "record the current design scope and check its draft grant first")
		return
	}
	writeJSON(w, 200, map[string]string{"file": file})
}

// Wake only the designer assigned to this exact product decision. Task
// authorization is checked again for every Figma write, including retries.
func (h *Handler) resumeDesignAfterGrant(r *http.Request, root db.Issue) bool {
	ctx := r.Context()
	cfg := h.Workbench
	if root.Status != "in_progress" || scopeText(root) == "" || root.AssigneeType.String != "agent" || cfg.products[root.ProjectID].Lead != root.AssigneeID {
		return false
	}
	def, p, err := issueworkflow.ForProject(ctx, h.Queries, cfg.workspace, root.ProjectID)
	if err != nil || def == nil || p.Visibility != "private" || p.ArchivedAt.Valid || p.LeadType.String != "agent" || p.LeadID != root.AssigneeID {
		return false
	}
	children, err := h.Queries.ListChildIssues(ctx, root.ID)
	if err != nil {
		return false
	}
	resumed := false
	for _, child := range children {
		if child.WorkspaceID != cfg.workspace || child.ProjectID != root.ProjectID || child.AssigneeType.String != "agent" || child.AssigneeID == root.AssigneeID || scopeText(child) != scopeText(root) {
			continue
		}
		step, ok := def.Step(child.Status)
		review, found := def.Step(step.NextStatusKey)
		if !ok || !found || step.Handler.Type != issueworkflow.HandlerAgent || step.Handler.ID != uuidToString(child.AssigneeID) || review.Handler.Type != issueworkflow.HandlerAgent || review.Handler.ID != uuidToString(root.AssigneeID) || review.BackStatusKey != step.StatusKey {
			continue
		}
		active, e := h.Queries.HasActiveTaskForIssueAndAgent(ctx, db.HasActiveTaskForIssueAndAgentParams{IssueID: child.ID, AgentID: child.AssigneeID})
		if e != nil || active {
			continue
		}
		note := fmt.Sprintf("The owner approved a draft destination on the parent for this version. Resume the assigned design now. A grant ending in /copy/<source-frame> explicitly allows a NEW frame in free space on the source page. Use figma_designer.figma_draft only for writes. Never edit, move or delete an existing frame. Verify the resulting screenshot and prior frame positions, post the new node link and evidence on this design issue, then submit it to the configured %s step for independent product review. Do not submit on an unverified write.", review.StatusKey)
		_, e = h.TaskService.EnqueueTaskForIssueWithHandoff(ctx, child, note, cfg.owner)
		if e == nil || errors.Is(e, service.ErrDuplicatePendingTask) {
			resumed = true
		} else {
			slog.Warn("draft approved but designer could not be resumed", "issue", uuidToString(child.ID), "error", e)
		}
	}
	return resumed
}
