package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/multica-ai/multica/server/internal/issueworkflow"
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
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req) != nil || req.Link == nil {
		writeError(w, 400, "missing draft link")
		return
	}
	link := strings.TrimSpace(*req.Link)
	file, page, valid := draftTarget(link)
	if link != "" && !valid {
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
		source, managed := h.Workbench.sourceOf(row)
		if !managed || row.Revision != req.Revision || row.ParentIssueID.Valid || (link != "" && (source.paused() || row.Status == "done" || row.Status == "cancelled")) {
			return row, errors.New("stale draft target")
		}
		current := parseIssueMetadata(row.Metadata)[draftKey]
		if link == "" {
			if current == nil {
				return row, nil
			}
			_, err = q.DeleteIssueMetadataKey(ctx, db.DeleteIssueMetadataKeyParams{ID: row.ID, WorkspaceID: row.WorkspaceID, Key: draftKey})
		} else {
			key := strconv.FormatInt(source.Version, 10) + "/" + file + "/" + page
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
	writeJSON(w, 200, map[string]bool{"acknowledged": true})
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
	source, managed := cfg.sourceOf(root)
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
	grant, _ := parseIssueMetadata(root.Metadata)[draftKey].(string)
	parts := strings.Split(grant, "/")
	if len(parts) != 3 || parts[0] != strconv.FormatInt(source.Version, 10) || !pageIDRE.MatchString(parts[2]) {
		deny()
		return
	}
	writeJSON(w, 200, map[string]any{"file": parts[1], "page": parts[2], "issue": child.ID, "version": source.Version, "revision": child.Revision})
}
