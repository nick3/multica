package handler

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/multica-ai/multica/server/internal/yunxiao"
)

func TestWorkbenchYunxiaoSettings(t *testing.T) {
	t.Setenv("MULTICA_YUNXIAO_DIR", t.TempDir())
	t.Setenv("MULTICA_YUNXIAO_SECRET_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)))
	h := useWorkbenchForTest(t, testWorkspaceID, testWorkspaceID)
	cfg := h.Workbench
	cfg.organization = "org"
	store := cfg.newYunxiaoStore()
	cfg.yunxiao = store
	if b, err := store.load(); err != nil || b.Mode != "codex" {
		t.Fatal("incorrect default")
	}
	b := yunxiaoBinding{Mode: "token", Token: "example-secret-value", User: yunxiao.Identity{ID: "service"}}
	if err := store.save(b); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(store.file)
	if err != nil || bytes.Contains(data, []byte(b.Token)) {
		t.Fatal("unsealed credential")
	}
	if read, err := cfg.newYunxiaoStore().load(); err != nil || read != b {
		t.Fatal("did not survive restart")
	}
	cfg.organization = "another"
	if _, err := cfg.newYunxiaoStore().load(); err == nil {
		t.Fatal("wrong organization accepted")
	}
	cfg.organization = "org"
	const path = "/api/workbench/yunxiao"
	req := workbenchRequest(t, path, nil)
	req.Method = http.MethodGet
	rec := httptest.NewRecorder()
	h.WorkbenchYunxiao(rec, req)
	if rec.Code != 200 || bytes.Contains(rec.Body.Bytes(), []byte(b.Token)) || !bytes.Contains(rec.Body.Bytes(), []byte("service")) {
		t.Fatal("invalid owner response")
	}
	req.Header.Set("X-Actor-Source", "task_token")
	rec = httptest.NewRecorder()
	h.WorkbenchYunxiao(rec, req)
	if rec.Code != 403 {
		t.Fatal("agent inspected settings")
	}
	for _, foreign := range []bool{true, false} {
		req := workbenchRequest(t, path, map[string]string{"action": "paused"})
		if foreign {
			req.Header.Set("Origin", "https://other.invalid")
		}
		rec := httptest.NewRecorder()
		h.WorkbenchYunxiao(rec, req)
		got, err := store.load()
		if err != nil || foreign && (rec.Code != 403 || got != b) || !foreign && (rec.Code != 200 || got.Mode != "paused" || got.Token != "") {
			t.Fatal("incorrect disconnect", rec.Code)
		}
	}
	if err := os.WriteFile(store.file, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.load(); err == nil {
		t.Fatal("corrupt credential fell back to personal connection")
	}
}
