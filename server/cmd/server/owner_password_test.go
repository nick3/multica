package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

func TestOwnerPasswordSignInFlow(t *testing.T) {
	const origin = "https://workbench.example.test"
	t.Setenv("MULTICA_APP_URL", origin)
	t.Setenv("FRONTEND_ORIGIN", origin)
	t.Setenv("FF_PERSONAL_WORKBENCH", "true")
	t.Setenv("MULTICA_WORKBENCH_OWNER", testUserID)
	t.Setenv("MULTICA_WORKBENCH_WORKSPACE", testWorkspaceID)
	t.Setenv("MULTICA_OWNER_PASSWORD_DIR", t.TempDir())
	t.Setenv("MULTICA_WORKBENCH_INTAKE", "")
	mail := service.NewEmailService()
	codes := make(chan string, 1)
	mail.SetVerificationCodeSender(func(_ string, code string) error { codes <- code; return nil })
	router, _ := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{
		EmailService: mail, FeatureFlags: featureflag.NewService(featureflag.NewEnvProvider("FF_")),
	})
	var cookies []*http.Cookie
	call := func(path string, input map[string]string, want int) *httptest.ResponseRecorder {
		t.Helper()
		method := http.MethodGet
		if input != nil {
			method = http.MethodPost
		}
		b, _ := json.Marshal(input)
		r := httptest.NewRequest(method, origin+path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Workspace-ID", testWorkspaceID)
		r.Header.Set("X-Workbench-Request", "1")
		for _, c := range cookies {
			r.AddCookie(c)
			if c.Name == auth.SessionCSRFCookieName {
				r.Header.Set(auth.CSRFHeaderName, c.Value)
			}
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Fatalf("%s: got %d, want %d", path, rec.Code, want)
		}
		return rec
	}
	flags := func(enabled bool) {
		t.Helper()
		var cfg struct {
			Flags map[string]bool `json:"feature_flags"`
		}
		if json.Unmarshal(call("/api/config", nil, 200).Body.Bytes(), &cfg) != nil || !cfg.Flags["workbench_password_setup"] || cfg.Flags["workbench_password_login"] != enabled {
			t.Fatal("incorrect password flags")
		}
	}
	flags(false)
	call("/auth/send-code", map[string]string{"email": integrationTestEmail}, 200)
	var code string
	select {
	case code = <-codes:
	case <-t.Context().Done():
		t.Fatal("no verification code")
	}
	cookies = call("/auth/verify-code", map[string]string{"email": integrationTestEmail, "code": code}, 200).Result().Cookies()
	const pass = "a test passphrase for this fixture"
	call("/api/workbench/password", map[string]string{"password": pass}, 200)
	cookies = nil
	flags(true)
	call("/auth/password", map[string]string{"email": integrationTestEmail, "password": "incorrect"}, 400)
	cookies = call("/auth/password", map[string]string{"email": integrationTestEmail, "password": pass}, 200).Result().Cookies()
	call("/api/me", nil, 200)
	call("/api/workbench/password", map[string]string{"password": pass}, 403)
}
