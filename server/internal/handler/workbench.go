package handler

import (
	"encoding/json"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
)

// The board uses the same workspace, issues and run history as the rest of
// Multica. Import rights belong to one run-only automation and its owner.
type PersonalWorkbench struct {
	desktop      *desktopVerifier
	writeback    bool
	autoCopy     string
	password     *ownerPassword
	yunxiao      *yunxiaoStore
	workspace    pgtype.UUID
	owner        pgtype.UUID
	origin       string
	pilot        pgtype.UUID
	director     pgtype.UUID
	routes       map[string]workbenchRoute
	inbox        pgtype.UUID
	organization string
	products     map[pgtype.UUID]workbenchProduct
}

// Products are destinations, independent of the source project directory.
type workbenchProduct struct {
	Project     pgtype.UUID       `json:"project_id"`
	Lead        pgtype.UUID       `json:"lead_id"`
	Hints       []string          `json:"hints"`
	Designs     []workbenchDesign `json:"designs"`
	LibraryPath string            `json:"library,omitempty"`
	library     *productLibrary
}

type workbenchDesign struct {
	File    string `json:"file"`
	Page    string `json:"page"`
	Edition string `json:"edition"`
	School  string `json:"school"`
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
	cfg.desktop = newDesktopVerifier(os.Getenv("MULTICA_WORKBENCH_DESKTOP_PUBLIC_KEY"))
	cfg.initPassword(os.Getenv("MULTICA_OWNER_PASSWORD_DIR"))
	raw := os.Getenv("MULTICA_WORKBENCH_INTAKE")
	if raw == "" {
		return cfg
	}
	var intake struct {
		Organization string                    `json:"organization"`
		Products     []workbenchProduct        `json:"products"`
		Pilot        pgtype.UUID               `json:"autopilot_id"`
		Director     pgtype.UUID               `json:"director_id"`
		Routes       map[string]workbenchRoute `json:"routes"`
		Inbox        pgtype.UUID               `json:"inbox"`
	}
	if json.Unmarshal([]byte(raw), &intake) != nil || !intake.Pilot.Valid || !intake.Director.Valid || (len(intake.Routes) == 0) == (len(intake.Products) == 0) {
		slog.Warn("workbench intake disabled: invalid automation scope")
		return cfg
	}
	for _, route := range intake.Routes {
		if !route.Project.Valid || route.Project == intake.Inbox && route.Dispatch {
			slog.Warn("workbench intake disabled: invalid destination")
			return cfg
		}
	}
	if len(intake.Products) > 0 {
		if !sourcePart.MatchString(intake.Organization) || !intake.Inbox.Valid {
			slog.Warn("workbench intake disabled: missing source organization or triage inbox")
			return cfg
		}
		products := make(map[pgtype.UUID]workbenchProduct)
		leads := make(map[pgtype.UUID]bool)
		pages := make(map[string]bool)
		for _, p := range intake.Products {
			if !p.Project.Valid || !p.Lead.Valid || p.Lead == intake.Director || p.Project == intake.Inbox || products[p.Project].Project.Valid || leads[p.Lead] {
				slog.Warn("workbench intake disabled: invalid product or lead")
				return cfg
			}
			for _, d := range p.Designs {
				key := d.File + "/" + d.Page
				if pages[key] || !pageIDRE.MatchString(d.Page) || !filePathRE.MatchString("/design/"+d.File) || strings.Contains(d.File, "/") || !validEdition(d.Edition, d.School) {
					slog.Warn("workbench intake disabled: ambiguous design page")
					return cfg
				}
				pages[key] = true
			}
			if p.LibraryPath != "" {
				p.library = loadProductLibrary(p)
				if p.library == nil {
					slog.Warn("product memory disabled: check the private library and its project binding")
				}
			}
			products[p.Project] = p
			leads[p.Lead] = true
		}
		cfg.organization, cfg.products = intake.Organization, products
		cfg.autoCopy = os.Getenv("MULTICA_WORKBENCH_AUTO_COPY")
	}
	cfg.pilot, cfg.director = intake.Pilot, intake.Director
	if cfg.organization != "" {
		cfg.yunxiao = cfg.newYunxiaoStore()
		cfg.writeback = !isOfficialCloudDeployment() && os.Getenv("MULTICA_YUNXIAO_WRITEBACK") == "true"
	}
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
	paired, _ := r.Context().Value(desktopProofKey{}).(bool)
	return h.hasWorkbenchAccess(r) && ((fromCookie && r.Header.Get("Origin") == h.Workbench.origin) || (!fromCookie && paired)) &&
		r.Header.Get("X-Workbench-Request") == "1" && err == nil && kind == "application/json"
}

func (h *Handler) WorkbenchAccess(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": h.hasWorkbenchAccess(r)})
}
