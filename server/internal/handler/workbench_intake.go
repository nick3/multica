package handler

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	sourceKey          = "workbench.source"
	sourceSpace        = "workbench.space"
	sourceName         = "workbench.space_name"
	sourceVersion      = "workbench.version"
	sourceObserved     = "workbench.observed"
	sourceAvailability = "workbench.availability"
)

func isWorkbenchSourceKey(key string) bool {
	return strings.HasPrefix(key, "workbench.")
}

var sourcePart = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

type workbenchSource struct {
	Account      string
	Space        string
	Name         string
	Key          string
	Updated      int64
	Availability string
}

func (s workbenchSource) metadata() map[string]json.RawMessage {
	key, _ := json.Marshal(s.Key)
	space, _ := json.Marshal(s.Space)
	meta := map[string]json.RawMessage{
		sourceKey: key, sourceSpace: space,
		sourceVersion: json.RawMessage(strconv.FormatInt(s.Updated, 10))}
	if s.Account != "" {
		meta["workbench.account"], _ = json.Marshal(s.Account)
	}
	if s.Name != "" {
		meta[sourceName], _ = json.Marshal(s.Name)
	}
	return meta
}

// Preserve previously imported identities across title/project changes. A
// stable workspace namespace also makes the unique constraint the final
// arbiter if two automation runs race or the first response gets lost.
func (cfg *PersonalWorkbench) issueID(key string) pgtype.UUID {
	raw, _ := json.Marshal(key)
	name := fmt.Sprintf("workbench/%x", sha256.Sum256(raw))
	return pgtype.UUID{Bytes: uuid.NewSHA1(cfg.workspace.Bytes, []byte(name)), Valid: true}
}

// Task identity headers have already been replaced by auth middleware. The
// same agent in a chat, a product issue or another automation cannot import.
func (h *Handler) intakeTask(r *http.Request) (*db.AgentTaskQueue, bool) {
	cfg := h.Workbench
	if cfg == nil || !cfg.pilot.Valid || ctxWorkspaceID(r.Context()) != uuidToString(cfg.workspace) ||
		!h.FeatureFlags.IsEnabled(r.Context(), featureflags.PersonalWorkbench, false) {
		return nil, false
	}
	if h.workbenchOwnerAction(r) {
		return nil, true
	}
	if r.Header.Get("X-Actor-Source") != "task_token" {
		return nil, false
	}
	id, err := util.ParseUUID(r.Header.Get("X-Task-ID"))
	if err != nil {
		return nil, false
	}
	ctx := r.Context()
	task, err := h.Queries.GetAgentTask(ctx, id)
	if err != nil || task.Status != "running" || task.IssueID.Valid || !task.AutopilotRunID.Valid ||
		task.OriginatorUserID != cfg.owner || task.AgentID != cfg.director || uuidToString(task.AgentID) != r.Header.Get("X-Agent-ID") {
		return nil, false
	}
	run, err := h.Queries.GetAutopilotRun(ctx, task.AutopilotRunID)
	if err != nil || run.TaskID != id || run.AutopilotID != cfg.pilot {
		return nil, false
	}
	pilot, err := h.Queries.GetAutopilotInWorkspace(ctx, db.GetAutopilotInWorkspaceParams{ID: cfg.pilot, WorkspaceID: cfg.workspace})
	if err == nil && pilot.Status == "active" && pilot.ExecutionMode == "run_only" && pilot.AssigneeType == "agent" && pilot.AssigneeID == task.AgentID &&
		pilot.CreatedByType == "member" && pilot.CreatedByID == cfg.owner {
		return &task, true
	}
	return nil, false
}

type workbenchIntakeRequest struct {
	Name         string `json:"space_name"`
	Space        string `json:"space"`
	Organization string `json:"organization"`
	Item         string `json:"item"`
	Updated      int64  `json:"updated"`
	Title        string `json:"title"`
	Description  string `json:"description"`
	Project      string `json:"project_id"`
	Dispatch     bool   `json:"dispatch"`
	Availability string `json:"availability"`
}

func (h *Handler) WorkbenchIntake(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	task, authorized := h.intakeTask(r)
	if !authorized {
		writeError(w, http.StatusForbidden, "not an authorized intake run")
		return
	}
	var in workbenchIntakeRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF || !sourcePart.MatchString(in.Organization) || !sourcePart.MatchString(in.Space) || !sourcePart.MatchString(in.Item) ||
		in.Updated <= 0 || in.Updated > 8640000000000000 || (in.Availability == "" && strings.TrimSpace(in.Title) == "") {
		writeError(w, http.StatusBadRequest, "expected a stable organization and item, positive millisecond version, project and title")
		return
	}
	if in.Availability != "" && (in.Dispatch || (in.Availability != "open" && in.Availability != "closed" && in.Availability != "missing")) {
		writeError(w, http.StatusBadRequest, "invalid assignment availability")
		return
	}
	projectID, ok := parseUUIDOrBadRequest(w, in.Project, "project_id")
	if !ok {
		return
	}
	cfg := h.Workbench
	route, allowed := cfg.routes[in.Organization+"/"+in.Space]
	dynamic := len(cfg.products) > 0
	if dynamic && task != nil && !allowsCandidate(task.Context, in) {
		writeError(w, 403, "use the exact candidate and source version from this scan")
		return
	}
	if dynamic {
		allowed = in.Organization == cfg.organization
	} else {
		allowed = allowed && (route.Project == projectID || cfg.inbox == projectID) && (!in.Dispatch || (route.Dispatch && projectID == route.Project))
	}
	if !allowed || len(in.Name) > 1024 {
		writeError(w, http.StatusForbidden, "source or project outside intake scope")
		return
	}
	if !h.requireProjectVisible(w, r, uuidToString(cfg.workspace), projectID, http.StatusNotFound, "project not found") {
		return
	}
	project, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{WorkspaceID: cfg.workspace, ID: projectID})
	if err != nil || project.Visibility != "private" || project.ArchivedAt.Valid {
		writeError(w, http.StatusNotFound, "private project not available")
		return
	}
	source := workbenchSource{Space: in.Space, Name: strings.TrimSpace(in.Name), Key: in.Organization + "/" + in.Item, Updated: in.Updated, Availability: in.Availability}
	if task != nil && cfg.yunxiao != nil {
		b, err := cfg.yunxiao.load()
		var run struct {
			Account string `json:"workbench_yunxiao_account"`
		}
		if len(task.Context) > 0 {
			_ = json.Unmarshal(task.Context, &run)
		}
		if err != nil || b.Mode == "paused" || run.Account != b.User.ID {
			writeError(w, 409, "refresh the intake account")
			return
		}
		source.Account = b.User.ID
	}
	if h.existingWorkbenchIssue(w, r, projectID, source) {
		return
	}
	if in.Availability != "" {
		writeError(w, http.StatusConflict, "availability requires an existing binding")
		return
	}
	if dynamic {
		product, ok := cfg.products[projectID]
		if (!ok && (projectID != cfg.inbox || in.Dispatch)) || source.Name == "" {
			writeError(w, 403, "choose a product or the unassigned inbox and include the source project name")
			return
		}
		if ok && (project.LeadType.String != "agent" || project.LeadID != product.Lead || !project.WorkflowID.Valid) {
			writeError(w, 409, "check the product workflow and lead")
			return
		}
	}
	status := "backlog"
	if in.Dispatch {
		if !h.workbenchOwnerAction(r) && !h.dispatchEnabled(r) {
			writeError(w, http.StatusForbidden, "automatic assignment is disabled")
			return
		}
		status = "in_progress"
	}
	h.createIssue(w, r, CreateIssueRequest{ProjectID: &in.Project, Title: in.Title, Description: &in.Description, Status: status, AllowDuplicate: true, PRAutoCompleteDisabled: true}, &source)
}

type sourceState struct {
	Account      string `json:"workbench.account"`
	Space        string `json:"workbench.space"`
	Key          string `json:"workbench.source"`
	Version      int64  `json:"workbench.version"`
	Observed     int64  `json:"workbench.observed"`
	Availability string `json:"workbench.availability"`
}

func (s sourceState) changed() bool { return s.Key != "" && s.Observed > s.Version }

func (s sourceState) paused() bool {
	return s.changed() || s.Availability == "closed" || s.Availability == "missing"
}

// Replays do not reset status, alter assignments or overwrite review work.
// A newer upstream revision requires a human check. Older deliveries can
// never clear that notice, including after a concurrent acknowledgement.
func (h *Handler) existingWorkbenchIssue(w http.ResponseWriter, r *http.Request, project pgtype.UUID, source workbenchSource) bool {
	cfg := h.Workbench
	id := cfg.issueID(source.Key)
	issue, err := h.Queries.GetIssueInWorkspace(r.Context(), db.GetIssueInWorkspaceParams{ID: id, WorkspaceID: cfg.workspace})
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot check import")
		return true
	}
	if issue.ProjectID != project {
		writeError(w, http.StatusConflict, "source already belongs to another project; review routing")
		return true
	}
	var state sourceState
	if json.Unmarshal(issue.Metadata, &state) != nil || (state.Key != "" && (state.Key != source.Key || state.Space != source.Space)) {
		writeError(w, http.StatusConflict, "source identity needs review")
		return true
	}
	if state.Key == "" && !h.workbenchOwnerAction(r) {
		writeError(w, http.StatusConflict, "the owner must confirm the existing source binding")
		return true
	}
	if state.Key == "" || state.Account != source.Account || source.Updated > max(state.Version, state.Observed) || (source.Availability != "" && state.Availability != source.Availability) {
		issue, err = h.changeSourceVersion(r, issue, source, false)
		if err != nil {
			writeError(w, http.StatusConflict, "source changed; retry intake")
			return true
		}
	}
	resp := issueToResponse(issue, h.getIssuePrefix(r.Context(), cfg.workspace))
	writeJSON(w, http.StatusOK, resp)
	return true
}

func (h *Handler) changeSourceVersion(r *http.Request, issue db.Issue, source workbenchSource, ack bool) (db.Issue, error) {
	version := source.Updated
	ctx := r.Context()
	changed := false
	result, err := wakeupWrite(h, r, func(q *db.Queries) (db.Issue, error) {
		row, err := q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{ID: issue.ID, WorkspaceID: issue.WorkspaceID})
		if err != nil {
			return row, err
		}
		var state sourceState
		if row.ProjectID != issue.ProjectID || json.Unmarshal(row.Metadata, &state) != nil {
			return row, errors.New("import binding changed")
		}
		// One-time adoption of an unassigned issue under the same source ID.
		// Only the owner may bind it. Keep all native fields and discussions.
		if state.Key == "" && source.Availability == "" && !ack && h.workbenchOwnerAction(r) && row.CreatorType == "member" && row.CreatorID == h.Workbench.owner &&
			!row.ParentIssueID.Valid && !row.AssigneeID.Valid && h.Workbench.issueID(source.Key) == row.ID {
			for key, value := range source.metadata() {
				if _, err := q.SetIssueMetadataKey(ctx, db.SetIssueMetadataKeyParams{ID: row.ID, WorkspaceID: row.WorkspaceID, Key: key, Value: value}); err != nil {
					return row, err
				}
			}
			changed = true
			return q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: row.ID, WorkspaceID: row.WorkspaceID})
		}
		if state.Key == "" || h.Workbench.issueID(state.Key) != row.ID || (!ack && (state.Space != source.Space || state.Key != source.Key)) {
			return row, errors.New("import binding changed")
		}
		latest := max(state.Observed, state.Version)
		if !ack && version < latest {
			return row, nil
		}
		if !ack && state.Account != source.Account && source.Availability != "missing" {
			account, _ := json.Marshal(source.Account)
			if _, err := q.SetIssueMetadataKey(ctx, db.SetIssueMetadataKeyParams{ID: row.ID, WorkspaceID: row.WorkspaceID, Key: "workbench.account", Value: account}); err != nil {
				return row, err
			}
			changed = true
		}
		if !ack && source.Availability != "" && source.Availability != state.Availability {
			value, _ := json.Marshal(source.Availability)
			if _, err := q.SetIssueMetadataKey(ctx, db.SetIssueMetadataKeyParams{ID: row.ID, WorkspaceID: row.WorkspaceID, Key: sourceAvailability, Value: value}); err != nil {
				return row, err
			}
			changed = true
		}
		key := sourceObserved
		if ack {
			if row.Revision != issue.Revision || !state.changed() || state.Observed != version {
				return row, errors.New("revision changed")
			}
			key = sourceVersion
		} else if version == latest {
			if changed {
				return q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: row.ID, WorkspaceID: row.WorkspaceID})
			}
			return row, nil
		}
		updated, err := q.SetIssueMetadataKey(ctx, db.SetIssueMetadataKeyParams{ID: row.ID, WorkspaceID: row.WorkspaceID, Key: key, Value: []byte(strconv.FormatInt(version, 10))})
		if err != nil {
			return row, err
		}
		changed = true
		return q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: updated.ID, WorkspaceID: updated.WorkspaceID})
	})
	if err == nil && changed {
		ws := uuidToString(issue.WorkspaceID)
		actor, id := h.resolveActor(r, requestUserID(r), ws)
		h.publish(protocol.EventIssueUpdated, ws, actor, id, map[string]any{"issue": issueToResponse(result, h.getIssuePrefix(ctx, issue.WorkspaceID))})
	}
	return result, err
}

func (h *Handler) AcknowledgeWorkbenchSource(w http.ResponseWriter, r *http.Request) {
	if !h.workbenchOwnerAction(r) {
		writeError(w, http.StatusForbidden, "use the owner's workbench")
		return
	}
	var req struct {
		ID       string `json:"id"`
		Revision int64  `json:"revision"`
		Version  int64  `json:"version"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil || req.Version <= 0 || req.ID == "" {
		writeError(w, http.StatusBadRequest, "invalid version")
		return
	}
	issue, ok := h.loadIssueForUser(w, r, req.ID)
	if !ok {
		return
	}
	if issue.WorkspaceID != h.Workbench.workspace || issue.Revision != req.Revision {
		writeError(w, http.StatusConflict, "reload before acknowledging")
		return
	}
	if _, err := h.changeSourceVersion(r, issue, workbenchSource{Updated: req.Version}, true); err != nil {
		writeError(w, http.StatusConflict, "reload before acknowledging")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"acknowledged": true})
}
