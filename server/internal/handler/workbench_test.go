package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

func TestWorkbenchOwnerOnly(t *testing.T) {
	t.Setenv("FF_PERSONAL_WORKBENCH", "true")
	cfg := &PersonalWorkbench{workspace: parseUUID(testWorkspaceID), owner: parseUUID(testUserID), origin: "https://example.test"}
	h := &Handler{Workbench: cfg, FeatureFlags: featureflag.NewService(featureflag.NewEnvProvider("FF_"))}
	member := db.Member{WorkspaceID: cfg.workspace, UserID: cfg.owner, Role: "owner"}
	req := httptest.NewRequest(http.MethodGet, "/api/workbench/board", nil)
	req.Header.Set("X-User-ID", testUserID)
	req = req.WithContext(middleware.SetMemberContext(t.Context(), testWorkspaceID, member))
	if !h.hasWorkbenchAccess(req) {
		t.Fatal("owner denied")
	}
	for _, source := range []string{"task_token", "mcp", "unknown"} {
		machine := req.Clone(req.Context())
		machine.Header.Set("X-Actor-Source", source)
		if h.hasWorkbenchAccess(machine) {
			t.Errorf("allowed %q", source)
		}
	}
	other := req.Clone(req.Context())
	other.Header.Set("X-User-ID", testWorkspaceID)
	pat := req.WithContext(middleware.WithPersonalAccessToken(req.Context(), middleware.PATAuth{UserID: testUserID}))
	wrongWorkspace := req.WithContext(middleware.SetMemberContext(req.Context(), testUserID, member))
	if h.hasWorkbenchAccess(other) || h.hasWorkbenchAccess(pat) || h.hasWorkbenchAccess(wrongWorkspace) {
		t.Error("access escaped owner or workspace")
	}
	post := httptest.NewRequest(http.MethodPost, "/api/workbench/deliveries", strings.NewReader(`{"action":"approve"}`)).WithContext(req.Context())
	post.Header.Set("X-User-ID", testUserID)
	post.Header.Set("Content-Type", "application/json")
	post.Header.Set("X-Workbench-Request", "1")
	post.AddCookie(&http.Cookie{Name: auth.AuthCookieName, Value: "session"})
	post.Header.Set("Origin", "https://other.example.test")
	rec := httptest.NewRecorder()
	h.ServeWorkbench(rec, post)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("foreign origin: %d", rec.Code)
	}
	post.Header.Set("Origin", cfg.origin)
	post.Header.Set("Authorization", "Bearer cli")
	rec = httptest.NewRecorder()
	h.ServeWorkbench(rec, post)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bearer auth must not submit decisions: %d", rec.Code)
	}
	t.Setenv("FF_PERSONAL_WORKBENCH", "false")
	if h.hasWorkbenchAccess(req) {
		t.Error("disabled flag still grants access")
	}
}

func TestWorkbenchPaths(t *testing.T) {
	for _, path := range []string{"/sync", "/history", "/board", "/items/A-1/docs/0", "/items/A-1/../sync", "/screens/0/a.png", "//host", "/deliveries?op=approve"} {
		if workbenchPath(http.MethodPost, path) != "" {
			t.Error("unexpected write route", path)
		}
	}
	if workbenchPath(http.MethodGet, "/sync") != "" || workbenchPath(http.MethodGet, "/items/DEMO-12/docs/0") != "/api/items/DEMO-12/docs/0" {
		t.Error("read allowlist")
	}
}

func TestWorkbenchProjectionSurvivesReconnectAndRenames(t *testing.T) {
	ws, owner := parseUUID(testWorkspaceID), parseUUID(testUserID)
	project := dbfx.Project(t, "Workbench", testutil.Cols{"visibility": "private"})
	addProjectMemberRow(t, project, testUserID)
	card := workbenchCard{Key: strings.Repeat("b", 64), ProjectKey: strings.Repeat("a", 64), Code: "DEMO-1", Title: "Example", Lane: "waiting"}
	var online atomic.Bool
	var payload atomic.Value
	payload.Store(card)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/board" {
			t.Error("sync attempted another operation")
			w.WriteHeader(400)
			return
		}
		if !online.Load() {
			w.WriteHeader(503)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"cards": []any{payload.Load()}})
	}))
	defer source.Close()
	client := source.Client()
	client.Transport = workbenchTestTransport{target: source.URL, base: client.Transport}
	cfg := &PersonalWorkbench{workspace: ws, owner: owner, origin: "https://example.test", projects: map[string]pgtype.UUID{card.ProjectKey: parseUUID(project)}, client: client}
	h := &Handler{Workbench: cfg, Queries: testHandler.Queries, TxStarter: testPool, IssueService: testHandler.IssueService, Bus: testHandler.Bus}
	sync := func() db.Issue {
		t.Helper()
		if err := h.syncWorkbench(t.Context()); err != nil {
			t.Fatal(err)
		}
		item, err := h.Queries.GetIssueInWorkspace(t.Context(), db.GetIssueInWorkspaceParams{WorkspaceID: ws, ID: cfg.issueID(card.Key)})
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	online.Store(true)
	first := sync()
	if first.AssigneeID.Valid || first.Status != "in_review" || first.ProjectID != parseUUID(project) {
		t.Fatal("unexpected assignment or mapping")
	}
	if again := sync(); again.ID != first.ID || again.Revision != first.Revision {
		t.Error("replay made a change")
	}
	online.Store(false)
	if h.syncWorkbench(t.Context()) == nil || len(cfg.native.Load().Refs) != 1 {
		t.Error("disconnect lost projection")
	}
	card.Code = "DEMO-2"
	card.Lane = "done"
	payload.Store(card)
	online.Store(true)
	last := sync()
	if last.Number != first.Number || last.Status != "done" || !strings.Contains(last.Title, card.Code) {
		t.Error("rename created another issue or lost status")
	}
	removeProjectMemberRow(t, project, testUserID)
	if h.syncWorkbench(t.Context()) == nil || len(cfg.native.Load().Refs) != 0 {
		t.Error("projection survived loss of project access")
	}
}

type workbenchTestTransport struct {
	target string
	base   http.RoundTripper
}

func (tr workbenchTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	target, err := http.NewRequestWithContext(req.Context(), req.Method, tr.target+req.URL.Path, req.Body)
	if err != nil {
		return nil, err
	}
	return tr.base.RoundTrip(target)
}
