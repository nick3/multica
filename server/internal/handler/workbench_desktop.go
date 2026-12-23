package handler

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/auth"
)

type desktopProofKey struct{}
type desktopVerifier struct {
	key  ed25519.PublicKey
	mu   sync.Mutex
	seen map[string]int64
}

func newDesktopVerifier(encoded string) *desktopVerifier {
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil
	}
	return &desktopVerifier{key: key, seen: make(map[string]int64)}
}

// The device proof supplements the authenticated owner's session. Neither a
// platform header nor an opaque renderer origin authenticates a desktop.
func (h *Handler) VerifyWorkbenchDesktop(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proof := r.Header.Get("X-Workbench-Proof")
		if proof == "" {
			if r.Header.Get("X-Workbench-Request") == "1" && r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/api/issues/") && !h.workbenchOwnerAction(r) {
				writeError(w, http.StatusForbidden, "owner session required")
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		cfg := h.Workbench
		if !h.hasWorkbenchAccess(r) || cfg.desktop == nil || r.Header.Get("X-Workbench-Request") != "1" ||
			!strings.HasPrefix(cfg.origin, "https://") || r.URL.RawQuery != "" ||
			!(r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/api/workbench/") || r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/api/issues/")) ||
			!cfg.desktop.verify(r, cfg.origin, proof) {
			writeError(w, http.StatusForbidden, "check desktop pairing and sign-in")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), desktopProofKey{}, true)))
	})
}

func (v *desktopVerifier) verify(r *http.Request, origin, proof string) bool {
	token, cookie := sessionTokenFromRequest(r)
	if cookie || token == "" {
		return false
	}
	claims, err := auth.ParseSessionToken(token)
	if err != nil || claims["sub"] != requestUserID(r) || !auth.SessionExpiry(claims).After(time.Now()) {
		return false
	}
	stamp, encoded, ok := strings.Cut(proof, ".")
	ms, err := strconv.ParseInt(stamp, 10, 64)
	now := time.Now().UnixMilli()
	const window = 60000
	if !ok || err != nil || ms < now-window || ms > now+window {
		return false
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return false
	}
	const limit = 8 << 20
	if r.ContentLength < 0 || r.ContentLength > limit {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	r.Body.Close()
	if err != nil || len(body) > limit {
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	msg := fmt.Sprintf("%s\n%s\n%s\n%s\n%x\n%x", stamp, origin, r.Method, r.URL.EscapedPath(), sha256.Sum256([]byte(r.Header.Get("Authorization"))), sha256.Sum256(body))
	if !ed25519.Verify(v.key, []byte(msg), sig) {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for k, expiry := range v.seen {
		if expiry < now {
			delete(v.seen, k)
		}
	}
	if _, exists := v.seen[string(sig)]; exists {
		return false
	}
	v.seen[string(sig)] = ms + window
	return true
}
