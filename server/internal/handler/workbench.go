package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
)

// PersonalWorkbench is a single-owner, self-hosted integration. Only this
// server can speak to the local workflow process. The browser never receives
// its credential, filesystem location or an arbitrary forwarding capability.
type PersonalWorkbench struct {
	workspace pgtype.UUID
	owner     pgtype.UUID
	projects  map[string]pgtype.UUID
	origin    string
	token     string
	client    *http.Client
	native    atomic.Pointer[workbenchProjection]
}

func NewPersonalWorkbench(origin string) *PersonalWorkbench {
	owner, userErr := util.ParseUUID(os.Getenv("MULTICA_WORKBENCH_OWNER"))
	workspace, workspaceErr := util.ParseUUID(os.Getenv("MULTICA_WORKBENCH_WORKSPACE"))
	socket := os.Getenv("MULTICA_WORKBENCH_SOCKET")
	token := os.Getenv("MULTICA_WORKBENCH_TOKEN")
	app, err := url.Parse(origin)
	if err != nil || app.Host == "" || app.User != nil || (app.Scheme != "http" && app.Scheme != "https") ||
		app.Scheme+"://"+app.Host != origin || userErr != nil || workspaceErr != nil || !filepath.IsAbs(socket) || len(token) < 32 {
		slog.Warn("personal workbench disabled: incomplete local configuration")
		return nil
	}
	var projects map[string]pgtype.UUID
	if err := json.Unmarshal([]byte(os.Getenv("MULTICA_WORKBENCH_PROJECTS")), &projects); err != nil || len(projects) == 0 {
		slog.Warn("personal workbench disabled: missing project mappings")
		return nil
	}
	for key, project := range projects {
		if !workbenchKey.MatchString(key) || !project.Valid {
			slog.Warn("personal workbench disabled: invalid project mapping")
			return nil
		}
	}
	return &PersonalWorkbench{
		owner: owner, workspace: workspace, projects: projects, origin: origin, token: token,
		client: &http.Client{
			Timeout:       75 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
			}},
		},
	}
}

func (h *Handler) hasWorkbenchAccess(r *http.Request) bool {
	cfg := h.Workbench
	member, ok := ctxMember(r.Context())
	return cfg != nil && ok && member.Role == "owner" && member.UserID == cfg.owner && member.WorkspaceID == cfg.workspace &&
		requestUserID(r) == uuidToString(cfg.owner) && ctxWorkspaceID(r.Context()) == uuidToString(cfg.workspace) &&
		r.Header.Get("X-Actor-Source") == "" && !middleware.IsPersonalAccessToken(r.Context()) &&
		h.FeatureFlags.IsEnabled(r.Context(), featureflags.PersonalWorkbench, false)
}

func (h *Handler) WorkbenchAccess(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": h.hasWorkbenchAccess(r)})
}

var (
	workbenchItem     = regexp.MustCompile(`^/items/[A-Z0-9]+-[0-9]+$`)
	workbenchDocument = regexp.MustCompile(`^/items/[A-Z0-9]+-[0-9]+/docs/[0-9]{1,5}$`)
	workbenchScreen   = regexp.MustCompile(`^/screens/[0-4]/[a-f0-9]{64}\.png$`)
)

func workbenchPath(method, path string) string {
	if method == http.MethodGet {
		if workbenchScreen.MatchString(path) {
			return path
		}
		if path == "/board" || path == "/history" || workbenchDocument.MatchString(path) {
			return "/api" + path
		}
	}
	if (method == http.MethodGet || method == http.MethodPost) && (path == "/deliveries" || workbenchItem.MatchString(path)) {
		return "/api" + path
	}
	return ""
}

func (cfg *PersonalWorkbench) request(ctx context.Context, method, path string, body []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://workflow"+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := cfg.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	const maxBytes = 20 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, 0, err
	}
	if len(data) > maxBytes || resp.StatusCode < 200 || (resp.StatusCode >= 300 && resp.StatusCode < 400) {
		return nil, 0, http.ErrNotSupported
	}
	if resp.StatusCode == http.StatusOK && workbenchScreen.MatchString(path) {
		if !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
			return nil, 0, http.ErrNotSupported
		}
	} else if !json.Valid(data) {
		return nil, 0, http.ErrNotSupported
	}
	return data, resp.StatusCode, nil
}

func (h *Handler) ServeWorkbench(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !h.hasWorkbenchAccess(r) {
		writeError(w, http.StatusForbidden, "workbench unavailable")
		return
	}
	path := workbenchPath(r.Method, strings.TrimPrefix(r.URL.Path, "/api/workbench"))
	if path == "" {
		writeError(w, http.StatusNotFound, "unknown workbench operation")
		return
	}
	var body []byte
	if r.Method == http.MethodPost {
		// Cookie sessions also go through the server's CSRF validation. An
		// owner-scoped CLI token is insufficient to approve a delivery.
		_, fromCookie := sessionTokenFromRequest(r)
		kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if !fromCookie || r.Header.Get("Origin") != h.Workbench.origin || r.Header.Get("X-Workbench-Request") != "1" || err != nil || kind != "application/json" {
			writeError(w, http.StatusForbidden, "use the workbench to submit a decision")
			return
		}
		body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
		if err != nil || !json.Valid(body) {
			writeError(w, http.StatusBadRequest, "invalid workbench request")
			return
		}
	}
	data, status, err := h.Workbench.request(r.Context(), r.Method, path, body)
	if err != nil || status == http.StatusUnauthorized {
		writeError(w, http.StatusServiceUnavailable, "workflow offline")
		return
	}
	if status == http.StatusOK && path == "/api/board" {
		writeJSON(w, status, map[string]any{"snapshot": json.RawMessage(data), "native": h.Workbench.native.Load()})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if status == http.StatusOK && workbenchScreen.MatchString(path) {
		w.Header().Set("Content-Type", "image/png")
	}
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
