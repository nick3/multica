package handler

import (
	"bytes"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/auth"
)

func TestWorkbenchOwnerPassword(t *testing.T) {
	h := useWorkbenchForTest(t, testWorkspaceID, testWorkspaceID)
	user, err := h.Queries.GetUser(t.Context(), h.Workbench.owner)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/workbench/password"
	change := func(old, password string, foreign bool) int {
		req := workbenchRequest(t, path, map[string]string{"current": old, "password": password})
		if foreign {
			req.Header.Set("Origin", "https://different.invalid")
		}
		rec := httptest.NewRecorder()
		h.WorkbenchPassword(rec, req)
		return rec.Code
	}
	login := func(email, password string) int {
		req := newRequest("POST", "/auth/password", map[string]string{"email": email, "password": password})
		rec := httptest.NewRecorder()
		h.OwnerPasswordLogin(rec, req)
		if rec.Code == 200 {
			cookies := map[string]bool{}
			for _, c := range rec.Result().Cookies() {
				cookies[c.Name] = true
			}
			if !cookies[auth.AuthCookieName] || !cookies[auth.CSRFCookieName] || !cookies[auth.SessionCSRFCookieName] {
				t.Fatal("missing native session cookies")
			}
		}
		if bytes.Contains(rec.Body.Bytes(), []byte(password)) {
			t.Fatal("password disclosed")
		}
		return rec.Code
	}
	const first, second = "sample initial passphrase", "sample replacement passphrase"
	if login(user.Email, first) != 404 {
		t.Fatal("enabled without a store")
	}
	dir := t.TempDir()
	h.Workbench.initPassword(dir)
	store := h.Workbench.password
	if store == nil {
		t.Fatal("no password store")
	}
	if change("", first, false) != 403 {
		t.Fatal("unverified enrollment")
	}
	store.verified("wrong-session")
	if change("", first, false) != 403 {
		t.Fatal("cross-session proof")
	}
	req := workbenchRequest(t, path, nil)
	token, ok := sessionTokenFromRequest(req)
	if !ok {
		t.Fatal("no cookie")
	}
	store.verified(token)
	if change("", first, true) != 403 || change("", "short", false) != 400 {
		t.Fatal("origin or policy")
	}
	if v := change("", first, false); v != 200 {
		t.Fatalf("setup %d", v)
	}
	b, err := os.ReadFile(store.file)
	if err != nil || bytes.Contains(b, []byte(first)) {
		t.Fatal("password storage")
	}
	if change("", second, false) != 403 {
		t.Fatal("proof reused")
	}
	h.Workbench.initPassword(dir)
	store = h.Workbench.password
	if login("other@example.test", first) != 400 || login(user.Email, second) != 400 {
		t.Fatal("credentials not bound to owner")
	}
	if v := login(user.Email, first); v != 200 {
		t.Fatalf("password login %d", v)
	}
	if change("wrong", second, false) != 403 || change(first, second, false) != 200 || login(user.Email, first) != 400 || login(user.Email, second) != 200 {
		t.Fatal("credential rotation")
	}
	store.verified(token)
	store.expires = time.Now().Add(-time.Second)
	if change("", first, false) != 403 {
		t.Fatal("stale proof")
	}
	store.attempts = 8
	store.window = time.Now()
	if login(user.Email, second) != 429 {
		t.Fatal("rate limit")
	}
}
