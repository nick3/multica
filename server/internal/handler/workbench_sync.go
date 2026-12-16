package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var workbenchKey = regexp.MustCompile(`^[0-9a-f]{64}$`)
var workbenchStatuses = map[string]string{
	"inbox": "backlog", "doing": "in_progress", "blocked": "blocked", "waiting": "in_review", "done": "done", "stopped": "cancelled",
}

type workbenchCard struct {
	Key        string `json:"key"`
	ProjectKey string `json:"projectKey"`
	Code       string `json:"code"`
	Title      string `json:"title"`
	Lane       string `json:"lane"`
}

type workbenchRef struct {
	ID         string `json:"id"`
	Identifier string `json:"identifier"`
	ProjectID  string `json:"projectId"`
}

type workbenchProjection struct {
	Synced   time.Time               `json:"synced"`
	Refs     map[string]workbenchRef `json:"refs"`
	Projects map[string]pgtype.UUID  `json:"projects"`
}

// The upstream ID already includes its organization. Keep the same issue
// across project transfers, renames, input versions and review rounds.
func (cfg *PersonalWorkbench) issueID(key string) pgtype.UUID {
	return pgtype.UUID{Bytes: uuid.NewSHA1(cfg.workspace.Bytes, []byte("workbench/"+key)), Valid: true}
}

// Only mirror explicitly bound private projects. A card is never assigned,
// dispatched, reviewed or published as a side effect of this projection.
func (h *Handler) workbenchProjects(ctx context.Context) map[string]pgtype.UUID {
	cfg := h.Workbench
	allowed := make(map[string]pgtype.UUID)
	for key, id := range cfg.projects {
		project, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: id, WorkspaceID: cfg.workspace})
		if err != nil || project.Visibility != "private" || project.ArchivedAt.Valid {
			continue
		}
		members, err := h.Queries.ListProjectMemberUserIDs(ctx, db.ListProjectMemberUserIDsParams{ProjectID: id, WorkspaceID: cfg.workspace})
		if err == nil && slices.Contains(members, cfg.owner) {
			allowed[key] = id
		}
	}
	return allowed
}

func (h *Handler) syncWorkbenchCard(ctx context.Context, ws db.Workspace, project pgtype.UUID, card workbenchCard, prior db.ListIssueRefsInWorkspaceRow) (int32, error) {
	cfg := h.Workbench
	status := workbenchStatuses[card.Lane]
	if !project.Valid || status == "" || !workbenchKey.MatchString(card.Key) || !workbenchItem.MatchString("/items/"+card.Code) || strings.TrimSpace(card.Title) == "" {
		return 0, errors.New("unmapped workbench item")
	}
	title := util.SanitizeTextForPostgres(card.Code + " · " + card.Title)
	if !prior.ID.Valid {
		link := fmt.Sprintf("[Multica](%s/%s/workbench?item=%s)", cfg.origin, ws.Slug, card.Key)
		result, err := h.IssueService.Create(ctx, service.IssueCreateParams{
			WorkspaceID: ws.ID, ProjectID: project, Title: title, Description: ptrToText(&link), Status: status,
			Priority: "none", CreatorType: "member", CreatorID: cfg.owner, AllowDuplicate: true, PRAutoCompleteDisabled: true,
		}, service.IssueCreateOpts{ImportID: cfg.issueID(card.Key), BroadcastPayload: func(issue db.Issue, _ []db.Attachment, _ []db.IssueLabel) map[string]any {
			return map[string]any{"issue": issueToResponse(issue, ws.IssuePrefix)}
		}})
		return result.Issue.Number, err
	}
	if prior.Status == status && prior.Title == title && prior.ProjectID == project {
		return prior.Number, nil
	}
	current, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: ws.ID, ID: prior.ID})
	if err != nil {
		return 0, err
	}
	// An imported issue that a person later assigned to a team has an active
	// local owner. Never change that owner's status or wakeups from this loop.
	if current.AssigneeID.Valid || current.ParentIssueID.Valid || current.CreatorType != "member" || current.CreatorID != cfg.owner {
		return prior.Number, nil
	}
	updated, _, err := h.updateIssueWithStatusGuard(ctx, ws.ID, status, db.UpdateIssueParams{
		ID: prior.ID, Title: ptrToText(&title), Status: ptrToText(&status), ProjectID: project,
		ExpectedRevision: pgtype.Int8{Int64: current.Revision, Valid: true},
	}, map[string]json.RawMessage{"project_id": nil}, false)
	if err != nil {
		return 0, err
	}
	h.publish(protocol.EventIssueUpdated, uuidToString(ws.ID), "member", uuidToString(cfg.owner), map[string]any{"issue": issueToResponse(updated, ws.IssuePrefix)})
	return updated.Number, nil
}

func (h *Handler) syncWorkbench(ctx context.Context) error {
	cfg := h.Workbench
	member, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: cfg.workspace, UserID: cfg.owner})
	if err != nil || member.Role != "owner" {
		return errors.New("workbench owner unavailable")
	}
	ws, err := h.Queries.GetWorkspace(ctx, cfg.workspace)
	if err != nil || ws.DeletionPendingAt.Valid {
		return errors.New("workspace unavailable")
	}
	data, status, err := cfg.request(ctx, http.MethodGet, "/api/board", nil)
	if err != nil || status != http.StatusOK {
		return errors.New("workflow offline")
	}
	var board struct {
		Cards []workbenchCard `json:"cards"`
	}
	if err := json.Unmarshal(data, &board); err != nil || board.Cards == nil {
		return errors.New("invalid board")
	}
	ids := make([]pgtype.UUID, 0, len(board.Cards))
	for _, card := range board.Cards {
		ids = append(ids, cfg.issueID(card.Key))
	}
	rows, err := h.Queries.ListIssueRefsInWorkspace(ctx, db.ListIssueRefsInWorkspaceParams{WorkspaceID: ws.ID, Ids: ids})
	if err != nil {
		return err
	}
	existing := make(map[pgtype.UUID]db.ListIssueRefsInWorkspaceRow, len(rows))
	for _, row := range rows {
		existing[row.ID] = row
	}
	view := &workbenchProjection{Projects: h.workbenchProjects(ctx), Refs: make(map[string]workbenchRef, len(ids))}
	for index, card := range board.Cards {
		id := ids[index]
		project := view.Projects[card.ProjectKey]
		number, err := h.syncWorkbenchCard(ctx, ws, project, card, existing[id])
		if err != nil {
			continue
		}
		view.Refs[card.Key] = workbenchRef{ID: uuidToString(id), Identifier: fmt.Sprintf("%s-%d", ws.IssuePrefix, number), ProjectID: uuidToString(project)}
	}
	view.Synced = time.Now().UTC()
	cfg.native.Store(view)
	if len(view.Refs) != len(ids) {
		return errors.New("incomplete workbench mapping")
	}
	return nil
}

// Read the local feed independently of open tabs. Only the upstream workflow
// scheduler contacts the external tracker or starts agent work.
func (h *Handler) RunWorkbenchSync(ctx context.Context) {
	timer := time.NewTicker(30 * time.Second)
	defer timer.Stop()
	var degraded bool
	for ctx.Err() == nil {
		if h.FeatureFlags.IsEnabled(ctx, featureflags.PersonalWorkbench, false) {
			attempt, cancel := context.WithTimeout(ctx, 25*time.Second)
			err := h.syncWorkbench(attempt)
			cancel()
			if err != nil && !degraded {
				slog.Warn("workbench synchronization delayed")
			}
			if err == nil && degraded {
				slog.Info("workbench synchronization recovered")
			}
			degraded = err != nil
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}
