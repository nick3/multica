package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	"github.com/multica-ai/multica/server/internal/yunxiao"
)

type yunxiaoBinding struct {
	Mode  string           `json:"mode"`
	User  yunxiao.Identity `json:"user"`
	Token string           `json:"token,omitempty"`
}

type yunxiaoStore struct {
	mu   sync.Mutex
	file string
	box  *secretbox.Box
	aad  []byte
}

func (cfg *PersonalWorkbench) newYunxiaoStore() *yunxiaoStore {
	dir := os.Getenv("MULTICA_YUNXIAO_DIR")
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return &yunxiaoStore{}
		}
		dir = filepath.Join(base, "multica", "connections")
	}
	if !filepath.IsAbs(dir) {
		return &yunxiaoStore{}
	}
	id := uuidToString(cfg.workspace)
	store := &yunxiaoStore{file: filepath.Join(dir, "yunxiao-"+id+".sealed"), aad: []byte("yunxiao/v1/" + id + "/" + uuidToString(cfg.owner) + "/" + cfg.organization)}
	if os.Getenv("MULTICA_YUNXIAO_SECRET_KEY") != "" {
		if key, err := secretbox.LoadKey("MULTICA_YUNXIAO_SECRET_KEY"); err == nil {
			store.box, _ = secretbox.New(key)
		}
	} else if secret := os.Getenv("JWT_SECRET"); len(secret) >= 32 {
		key := sha256.Sum256([]byte("multica/yunxiao/v1\x00" + secret))
		store.box, _ = secretbox.New(key[:])
	}
	return store
}

var errYunxiaoStore = errors.New("check the connection store and encryption key")

func (s *yunxiaoStore) load() (yunxiaoBinding, error) {
	if s == nil {
		return yunxiaoBinding{Mode: "codex"}, nil
	}
	if s.file == "" {
		return yunxiaoBinding{}, errYunxiaoStore
	}
	raw, err := os.ReadFile(s.file)
	if errors.Is(err, os.ErrNotExist) {
		return yunxiaoBinding{Mode: "codex"}, nil
	}
	if err != nil || s.box == nil {
		return yunxiaoBinding{}, errYunxiaoStore
	}
	plaintext, err := s.box.OpenWithAAD(raw, s.aad)
	var b yunxiaoBinding
	if err != nil || json.Unmarshal(plaintext, &b) != nil || (b.Mode != "paused" && b.Mode != "codex" && (b.Mode != "token" || b.User.ID == "" || b.Token == "")) {
		return yunxiaoBinding{}, errYunxiaoStore
	}
	return b, nil
}

func (s *yunxiaoStore) save(b yunxiaoBinding) error {
	if s == nil || s.box == nil {
		return errYunxiaoStore
	}
	plaintext, err := json.Marshal(b)
	if err != nil {
		return err
	}
	raw, err := s.box.SealWithAAD(plaintext, s.aad)
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.file)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".yunxiao-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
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

func (h *Handler) WorkbenchYunxiao(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	cfg := h.Workbench
	if !h.hasWorkbenchAccess(r) || cfg.yunxiao == nil || cfg.organization == "" || (r.Method != http.MethodGet && !h.workbenchOwnerAction(r)) {
		writeError(w, 403, "use the owner's workbench")
		return
	}
	store := cfg.yunxiao
	if r.Method == http.MethodGet {
		b, err := store.load()
		if err != nil {
			b = yunxiaoBinding{Mode: "error"}
		}
		writeJSON(w, 200, map[string]any{"mode": b.Mode, "user": b.User, "organization": cfg.organization, "available": store.box != nil})
		return
	}
	var in struct {
		Action  string `json:"action"`
		Token   string `json:"token"`
		Account string `json:"account"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF || store.box == nil {
		writeError(w, 400, "check connection settings")
		return
	}
	next := yunxiaoBinding{Mode: in.Action}
	switch in.Action {
	case "probe", "token":
		token := strings.TrimSpace(in.Token)
		if token == "" || strings.ContainsAny(token, " \t\n\r") {
			writeError(w, 400, "invalid token")
			return
		}
		client := yunxiao.NewDirect(r.Context(), cfg.organization, "", token)
		defer client.Close()
		user, err := client.Probe()
		if err != nil {
			writeError(w, 422, "check account, project and work item read access")
			return
		}
		if in.Action == "probe" {
			writeJSON(w, 200, user)
			return
		}
		if user.ID != in.Account {
			writeError(w, 409, "recheck account")
			return
		}
		next.User, next.Token = user, token
	case "paused", "codex":
		if in.Token != "" {
			writeError(w, 400, "unexpected token")
			return
		}
	default:
		writeError(w, 400, "unknown connection action")
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	var busy bool
	err := h.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM autopilot_run WHERE autopilot_id=$1 AND completed_at IS NULL AND status IN ('running','issue_created'))`, cfg.pilot).Scan(&busy)
	if err != nil || busy {
		writeError(w, 409, "wait for the current scan to finish")
		return
	}
	if store.save(next) != nil {
		writeError(w, 503, "cannot save encrypted connection")
		return
	}
	writeJSON(w, 200, map[string]bool{"acknowledged": true})
}

func (h *Handler) WorkbenchYunxiaoScan(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	task, _ := h.intakeTask(r)
	if task == nil {
		writeError(w, 403, "use the intake automation")
		return
	}
	cfg := h.Workbench
	b, err := cfg.yunxiao.load()
	if err != nil || b.Mode != "token" || b.User.ID != r.URL.Query().Get("account") {
		writeError(w, 409, "check intake account")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	client := yunxiao.NewDirect(ctx, cfg.organization, b.User.ID, b.Token)
	defer client.Close()
	snapshot, err := client.Scan(ctx)
	if err != nil {
		writeError(w, 502, "check Yunxiao account and assignment access")
		return
	}
	tag, err := h.DB.Exec(ctx, `UPDATE agent_task_queue SET context=jsonb_set(coalesce(context,'{}'::jsonb),'{workbench_yunxiao_account}',to_jsonb($2::text)) WHERE id=$1 AND status='running'`, task.ID, b.User.ID)
	if err != nil || tag.RowsAffected() != 1 {
		writeError(w, 409, "scan is no longer active")
		return
	}
	writeJSON(w, 200, snapshot)
}

// Only accept typed read tools, never a caller-supplied path or request.
// A product lead can only retrieve the source of the active assignment.
func (h *Handler) WorkbenchYunxiaoRead(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	cfg := h.Workbench
	if cfg == nil || r.Header.Get("X-Actor-Source") != "task_token" || !h.FeatureFlags.IsEnabled(r.Context(), featureflags.PersonalWorkbench, false) {
		writeError(w, 403, "task required")
		return
	}
	var in struct {
		Name         string          `json:"name"`
		Args         json.RawMessage `json:"args"`
		Project      string          `json:"project"`
		Organization string          `json:"organization"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in) != nil || in.Organization != cfg.organization {
		writeError(w, 400, "check read scope")
		return
	}
	if task, _ := h.intakeTask(r); task == nil {
		root, source, ok := h.activeProductRequest(r)
		var args struct{ Space, Item string }
		if !ok || in.Project != uuidToString(root.ProjectID) || in.Name != yunxiao.DetailTool || json.Unmarshal(in.Args, &args) != nil || args.Space != source.Space || cfg.organization+"/"+args.Item != source.Key {
			writeError(w, 403, "read the assigned item only")
			return
		}
		if !h.requireProjectVisible(w, r, uuidToString(cfg.workspace), root.ProjectID, 404, "project not found") {
			return
		}
	} else if in.Project != "" {
		writeError(w, 403, "check director scope")
		return
	}
	b, err := cfg.yunxiao.load()
	if err != nil || b.Mode == "paused" {
		writeError(w, 409, "check Yunxiao connection")
		return
	}
	if b.Mode == "codex" {
		writeJSON(w, 200, map[string]bool{"local": true})
		return
	}
	client := yunxiao.NewDirect(r.Context(), cfg.organization, b.User.ID, b.Token)
	defer client.Close()
	data, err := client.Call(in.Name, in.Args)
	if err != nil {
		writeError(w, 422, "check assignment and Yunxiao read access")
		return
	}
	writeJSON(w, 200, map[string]any{"result": data})
}
