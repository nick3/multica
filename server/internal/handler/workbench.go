package handler

import (
	"encoding/json"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
)

// The board uses the same workspace, issues and run history as the rest of
// Multica. Import rights belong to one run-only automation and its owner.
type PersonalWorkbench struct {
	workspace pgtype.UUID
	owner     pgtype.UUID
	origin    string
	pilot     pgtype.UUID
	director  pgtype.UUID
	routes    map[string]workbenchRoute
	inbox     pgtype.UUID
}

type workbenchRoute struct {
	Project  pgtype.UUID `json:"project_id"`
	Dispatch bool        `json:"dispatch"`
}

func NewPersonalWorkbench(origin string) *PersonalWorkbench {
	owner, userErr := util.ParseUUID(os.Getenv("MULTICA_WORKBENCH_OWNER"))
	workspace, workspaceErr := util.ParseUUID(os.Getenv("MULTICA_WORKBENCH_WORKSPACE"))
	app, err := url.Parse(origin)
	if err != nil || app.Host == "" || app.User != nil || (app.Scheme != "http" && app.Scheme != "https") ||
		app.Scheme+"://"+app.Host != origin || userErr != nil || workspaceErr != nil {
		slog.Warn("personal workbench disabled: incomplete local configuration")
		return nil
	}
	cfg := &PersonalWorkbench{owner: owner, workspace: workspace, origin: origin}
	raw := os.Getenv("MULTICA_WORKBENCH_INTAKE")
	if raw == "" {
		return cfg
	}
	var intake struct {
		Pilot    pgtype.UUID               `json:"autopilot_id"`
		Director pgtype.UUID               `json:"director_id"`
		Routes   map[string]workbenchRoute `json:"routes"`
		Inbox    pgtype.UUID               `json:"inbox"`
	}
	if json.Unmarshal([]byte(raw), &intake) != nil || !intake.Pilot.Valid || !intake.Director.Valid || len(intake.Routes) == 0 {
		slog.Warn("workbench intake disabled: invalid automation scope")
		return cfg
	}
	for _, route := range intake.Routes {
		if !route.Project.Valid || route.Project == intake.Inbox && route.Dispatch {
			slog.Warn("workbench intake disabled: invalid destination")
			return cfg
		}
	}
	cfg.pilot, cfg.director = intake.Pilot, intake.Director
	cfg.routes, cfg.inbox = intake.Routes, intake.Inbox
	return cfg
}

func (h *Handler) hasWorkbenchAccess(r *http.Request) bool {
	cfg := h.Workbench
	member, ok := ctxMember(r.Context())
	return cfg != nil && ok && member.Role == "owner" && member.UserID == cfg.owner && member.WorkspaceID == cfg.workspace &&
		requestUserID(r) == uuidToString(cfg.owner) && ctxWorkspaceID(r.Context()) == uuidToString(cfg.workspace) &&
		r.Header.Get("X-Actor-Source") == "" && !middleware.IsPersonalAccessToken(r.Context()) &&
		h.FeatureFlags.IsEnabled(r.Context(), featureflags.PersonalWorkbench, false)
}

func (h *Handler) workbenchOwnerAction(r *http.Request) bool {
	_, fromCookie := sessionTokenFromRequest(r)
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return fromCookie && h.hasWorkbenchAccess(r) && r.Header.Get("Origin") == h.Workbench.origin &&
		r.Header.Get("X-Workbench-Request") == "1" && err == nil && kind == "application/json"
}

func (h *Handler) WorkbenchAccess(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": h.hasWorkbenchAccess(r)})
}
