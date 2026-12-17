package handler

import (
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

// Only an owner in the web app can authorize a page for this particular
// version. Strip share parameters. A later source revision voids the grant.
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
		current := parseIssueMetadata(row.Metadata)[draftKey]
		if link == "" {
			if current == nil {
				return row, nil
			}
			_, err = q.DeleteIssueMetadataKey(ctx, db.DeleteIssueMetadataKeyParams{ID: row.ID, WorkspaceID: row.WorkspaceID, Key: draftKey})
		} else {
			if current == key {
				return row, nil
			}
			raw, _ := json.Marshal(key)
			_, err = q.SetIssueMetadataKey(ctx, db.SetIssueMetadataKeyParams{ID: row.ID, WorkspaceID: row.WorkspaceID, Key: draftKey, Value: raw})
		}
		if err != nil {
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
		writeError(w, 403, "need an active design assignment and the owner's draft page for this version")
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
	grant, _ := parseIssueMetadata(root.Metadata)[draftKey].(string)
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

// Let the lead inspect an owner-confirmed school file for this assignment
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
		writeError(w, 403, "confirm this edition's design file on the request first")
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
