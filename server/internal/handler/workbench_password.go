package handler

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/auth"
	"golang.org/x/crypto/argon2"
	"golang.org/x/text/unicode/norm"
)

// Single-owner self-hosted installations only. Keep password records separate
// from user API responses, workspace settings, agent credentials and backups
// exported through the application.
type ownerPassword struct {
	file     string
	owner    string
	mu       sync.Mutex
	proof    [32]byte
	expires  time.Time
	attempts int
	window   time.Time
}

type ownerVerifier struct {
	Version    int
	Owner      string
	Salt, Hash []byte
}

func (cfg *PersonalWorkbench) passwords() *ownerPassword {
	if cfg == nil {
		return nil
	}
	return cfg.password
}

func (cfg *PersonalWorkbench) initPassword(dir string) {
	if !filepath.IsAbs(dir) || isOfficialCloudDeployment() {
		return
	}
	id := uuidToString(cfg.owner)
	cfg.password = &ownerPassword{owner: id, file: filepath.Join(dir, "owner-"+id+".json")}
}

func (s *ownerPassword) load() (ownerVerifier, error) {
	var v ownerVerifier
	b, err := os.ReadFile(s.file)
	if err != nil {
		return v, err
	}
	if json.Unmarshal(b, &v) != nil || v.Version != 1 || v.Owner != s.owner || len(v.Salt) != 16 || len(v.Hash) != 32 {
		return ownerVerifier{}, errors.New("invalid password record")
	}
	return v, nil
}

func deriveOwnerHash(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(norm.NFC.String(password)), salt, 3, 64*1024, 1, 32)
}

func (s *ownerPassword) save(password string) error {
	v := ownerVerifier{Version: 1, Owner: s.owner, Salt: make([]byte, 16)}
	if _, err := rand.Read(v.Salt); err != nil {
		return err
	}
	v.Hash = deriveOwnerHash(password, v.Salt)
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.file)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".password-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), s.file)
}

// Only a successful verification-code sign-in can bootstrap or recover the
// password. A sliding session renewal, bearer token or password sign-in cannot.
func (s *ownerPassword) verified(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.proof = sha256.Sum256([]byte(token))
	s.expires = time.Now().Add(10 * time.Minute)
}

func (s *ownerPassword) fresh(r *http.Request) bool {
	token, cookie := sessionTokenFromRequest(r)
	return cookie && time.Now().Before(s.expires) && s.proof == sha256.Sum256([]byte(token))
}

func (s *ownerPassword) allowAttempt(w http.ResponseWriter) bool {
	if time.Since(s.window) >= time.Minute {
		s.window = time.Now()
		s.attempts = 0
	}
	if s.attempts >= 8 {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "try again later")
		return false
	}
	s.attempts++
	return true
}

func passwordInput(w http.ResponseWriter, r *http.Request, out any) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err != nil || media != "application/json" || dec.Decode(out) != nil || dec.Decode(&struct{}{}) != io.EOF {
		writeError(w, 400, "invalid sign-in request")
		return false
	}
	return true
}

func (h *Handler) OwnerPasswordLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	s := h.Workbench.passwords()
	if s == nil {
		http.NotFound(w, r)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != h.Workbench.origin {
		writeError(w, 403, "invalid origin")
		return
	}
	var in struct{ Email, Password string }
	if !passwordInput(w, r, &in) {
		return
	}
	if !s.mu.TryLock() {
		writeError(w, 429, "try again later")
		return
	}
	defer s.mu.Unlock()
	if !s.allowAttempt(w) {
		return
	}
	v, err := s.load()
	if err != nil {
		writeError(w, 400, "invalid credentials")
		return
	}
	matched := subtle.ConstantTimeCompare(deriveOwnerHash(in.Password, v.Salt), v.Hash) == 1
	user, err := h.Queries.GetUser(r.Context(), h.Workbench.owner)
	if err != nil || !matched || !strings.EqualFold(strings.TrimSpace(in.Email), user.Email) || !auth.IsEmailAccessAllowed(user.Email) || user.DeletedAt.Valid || auth.IsTemporarilyDisabledUser(s.owner, user.Email) {
		writeError(w, 400, "invalid credentials")
		return
	}
	token, err := h.issueJWT(user)
	if err != nil || auth.SetAuthCookies(w, token) != nil {
		writeError(w, 500, "sign-in unavailable")
		return
	}
	s.attempts = 0
	writeJSON(w, 200, LoginResponse{Token: token, User: h.userToResponse(user)})
}

func (h *Handler) WorkbenchPassword(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	s := h.Workbench.passwords()
	if s == nil || !h.hasWorkbenchAccess(r) || (r.Method != http.MethodGet && !h.workbenchOwnerAction(r)) {
		writeError(w, 403, "owner session required")
		return
	}
	if !s.mu.TryLock() {
		writeError(w, 429, "try again later")
		return
	}
	defer s.mu.Unlock()
	v, err := s.load()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		writeError(w, 503, "check password storage")
		return
	}
	fresh := s.fresh(r)
	if r.Method == http.MethodGet {
		writeJSON(w, 200, map[string]bool{"configured": err == nil, "verified": fresh})
		return
	}
	var in struct{ Current, Password string }
	if !passwordInput(w, r, &in) {
		return
	}
	p := norm.NFC.String(in.Password)
	if n := utf8.RuneCountInString(p); n < 15 || n > 128 || strings.TrimSpace(p) == "" || strings.ContainsRune(p, 0) {
		writeError(w, 400, "use 15 to 128 characters")
		return
	}
	if !fresh {
		if err != nil || in.Current == "" {
			writeError(w, 403, "verify your account first")
			return
		}
		if !s.allowAttempt(w) {
			return
		}
		if subtle.ConstantTimeCompare(deriveOwnerHash(in.Current, v.Salt), v.Hash) != 1 {
			writeError(w, 403, "invalid credentials")
			return
		}
	}
	if err := s.save(p); err != nil {
		writeError(w, 503, "cannot save password")
		return
	}
	s.proof = [32]byte{}
	s.expires = time.Time{}
	s.attempts = 0
	writeJSON(w, 200, map[string]bool{"acknowledged": true})
}
