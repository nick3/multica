package handler

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func signDesktopFixture(t *testing.T, h *Handler, r *http.Request) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	h.Workbench.desktop = newDesktopVerifier(base64.StdEncoding.EncodeToString(pub))
	token, _, err := auth.RenewSessionToken(jwt.MapClaims{"sub": testUserID})
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Del("Cookie")
	r.Header.Set("Origin", "null")
	r.Header.Set("Authorization", "Bearer "+token)
	stamp := strconv.FormatInt(time.Now().UnixMilli(), 10)
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	r.Body = io.NopCloser(bytes.NewReader(b))
	message := fmt.Sprintf("%s\n%s\n%s\n%s\n%x\n%x", stamp, h.Workbench.origin, r.Method, r.URL.Path, sha256.Sum256([]byte("Bearer "+token)), sha256.Sum256(b))
	r.Header.Set("X-Workbench-Proof", stamp+"."+base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(message))))
}

func TestWorkbenchDesktopProof(t *testing.T) {
	h := useWorkbenchForTest(t, testWorkspaceID, testWorkspaceID)
	check := h.VerifyWorkbenchDesktop(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.workbenchOwnerAction(r) {
			w.WriteHeader(403)
			return
		}
		w.WriteHeader(204)
	})).ServeHTTP
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Header.Set("X-User-ID", testWorkspaceID) },
		func(r *http.Request) { r.Header.Set("X-Actor-Source", "task_token") },
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer cli") },
		func(r *http.Request) { r.Header.Del("X-Workbench-Proof"); r.Header.Set("X-Client-Platform", "desktop") },
		func(r *http.Request) { r.URL.Path = "/api/workbench/dispatch" },
		func(r *http.Request) { r.Body = io.NopCloser(bytes.NewReader([]byte("[]\n"))) },
	} {
		req := workbenchRequest(t, "/api/workbench/acknowledge", map[string]any{})
		signDesktopFixture(t, h, req)
		change(req)
		testutil.Call(t, check, req).Want(403)
	}
	req := workbenchRequest(t, "/api/workbench/acknowledge", map[string]any{})
	signDesktopFixture(t, h, req)
	testutil.Call(t, check, req).Want(204)
	testutil.Call(t, check, req).Want(403)
}
