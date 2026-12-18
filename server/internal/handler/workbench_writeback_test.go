package handler

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/yunxiao"
	"net/http/httptest"
	"os"
	"testing"
)

func TestWorkbenchWritebackJournal(t *testing.T) {
	t.Setenv("MULTICA_YUNXIAO_DIR", t.TempDir())
	t.Setenv("MULTICA_YUNXIAO_SECRET_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32)))
	cfg := useWorkbenchForTest(t, testWorkspaceID, testWorkspaceID).Workbench
	cfg.organization = "org"
	s := cfg.newYunxiaoStore()
	cfg.yunxiao = s
	if cfg.writesEnabled() {
		t.Fatal("writes must be opt-in")
	}
	cfg.writeback = true
	src := sourceState{Key: "org/item", Account: "self", Version: 100}
	id := cfg.issueID(src.Key)
	j, err := s.journal(id, src)
	if err != nil || j.Remote != 100 {
		t.Fatal("new journal", err)
	}
	rev := j.Rev
	j.Remote = 120
	j.Start = "sent"
	j.Result = "pending"
	j.Proposal = &yxDraft{Kind: "comment", Text: "sensitive proposal"}
	if err := s.persist(id, &j); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(s.journalPath(id))
	if err != nil || bytes.Contains(raw, []byte("sensitive proposal")) {
		t.Fatal("unprotected draft")
	}
	next, err := cfg.newYunxiaoStore().journal(id, src)
	if err != nil || next.Rev == rev || next.Result != "pending" || next.Start != "sent" {
		t.Fatal("lost replay guard")
	}
	if got := string(cfg.includeWriteVersions([]byte(`{"org/item":100}`), "self")); got != `{"org/item":120}` {
		t.Fatal(got)
	}
	if got := string(cfg.includeWriteVersions([]byte(`{"org/item":121}`), "self")); got != `{"org/item":121}` {
		t.Fatal("hidden remote update")
	}
	src.Account = "other"
	if other, err := s.journal(id, src); err != nil || other.Proposal != nil || other.Remote != 100 {
		t.Fatal("cross-account proposal")
	}
}
func TestWorkbenchWritebackDraft(t *testing.T) {
	d := yxDraft{Kind: "delivery", Text: "changes", Figma: "https://www.figma.com/design/abcdef1234/Name?node-id=4-6&t=private"}
	if !d.validate() || d.Figma != "https://www.figma.com/design/abcdef1234?node-id=4-6" {
		t.Fatal("bad public link")
	}
	for _, bad := range []yxDraft{{Kind: "start", Text: "force"}, {Kind: "status", Text: "test", Screenshot: "another"}, {Kind: "comment", Text: "x", Figma: "https://outside.example/design/abcde123?node-id=1-1"}, {Kind: "description", Text: "  "}} {
		if bad.validate() {
			t.Fatal("invalid draft")
		}
	}
}

func TestWorkbenchWritebackConfirmation(t *testing.T) {
	t.Setenv("MULTICA_YUNXIAO_DIR", t.TempDir())
	t.Setenv("MULTICA_YUNXIAO_SECRET_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32)))
	pm := dbfx.Agent(t, "Writeback lead", dbfx.Runtime(t, "Writeback runtime"))
	project := dbfx.Project(t, "Writeback product", testutil.Cols{"visibility": "private", "lead_type": "agent", "lead_id": pm})
	addProjectMemberRow(t, project, testUserID)
	h := useWorkbenchForTest(t, project, testWorkspaceID)
	cfg := h.Workbench
	cfg.products = map[pgtype.UUID]workbenchProduct{parseUUID(project): {Lead: parseUUID(pm)}}
	cfg.organization = "org"
	cfg.writeback = true
	cfg.yunxiao = cfg.newYunxiaoStore()
	b := yunxiaoBinding{Mode: "token", Token: "test-service-secret", User: yunxiao.Identity{ID: "self"}}
	if err := cfg.yunxiao.save(b); err != nil {
		t.Fatal(err)
	}
	source := workbenchSource{Key: "org/" + uuid.NewString(), Space: "alpha", Updated: 100, Account: "self"}
	id := cfg.issueID(source.Key)
	meta, _ := json.Marshal(source.metadata())
	dbfx.Issue(t, "Test issue", testutil.Cols{"id": uuidToString(id), "project_id": project, "status": "in_progress", "assignee_id": pm, "assignee_type": "agent", "metadata": string(meta)})
	row, src, _, err := h.yxLoad(t.Context(), id)
	if err != nil || !cfg.yxAssigned(row) {
		t.Fatal("assignment", err)
	}
	req := workbenchRequest(t, "/api/issues/"+uuidToString(id), nil)
	if _, a := h.yxAutomatic(req, "", row); a != "start" {
		t.Fatal("missing first dispatch")
	}
	if _, a := h.yxAutomatic(req, "in_progress", row); a != "" {
		t.Fatal("duplicate dispatch")
	}
	row.Status = "done"
	if _, a := h.yxAutomatic(req, "in_review", row); a != "delivery" {
		t.Fatal("owner acceptance")
	}
	if _, a := h.yxAutomatic(req, "in_progress", row); a != "" {
		t.Fatal("missing review")
	}
	req.Header.Set("X-Actor-Source", "task_token")
	if _, a := h.yxAutomatic(req, "in_review", row); a != "" {
		t.Fatal("agent cannot publish")
	}
	req.Header.Del("X-Actor-Source")
	row.ParentIssueID = id
	if _, a := h.yxAutomatic(req, "in_review", row); a != "" {
		t.Fatal("child acceptance")
	}
	j, _ := cfg.yunxiao.journal(id, src)
	in := yxInput{Issue: uuidToString(id), Version: 100, Action: "save", Rev: j.Rev, Draft: &yxDraft{Kind: "delivery", Text: "Owner-reviewed summary"}}
	post := func(other bool) int {
		req := workbenchRequest(t, "/api/workbench/yunxiao/writeback", in)
		if other {
			req.Header.Set("Origin", "https://other.test")
		}
		rec := httptest.NewRecorder()
		h.WorkbenchYunxiaoWriteback(rec, req)
		return rec.Code
	}
	if post(true) != 403 || post(false) != 200 || post(false) != 409 {
		t.Fatal("owner confirmation and stale form checks")
	}
	next, err := cfg.yunxiao.journal(id, src)
	if err != nil || next.Delivery == nil || next.Delivery.Text != in.Draft.Text || next.Result != "" {
		t.Fatal("staging must not publish")
	}
	in.Rev = next.Rev
	dbfx.Insert(t, "activity_log", testutil.Cols{"workspace_id": testWorkspaceID, "issue_id": uuidToString(id), "actor_type": "agent", "actor_id": pm, "action": "status_changed", "details": `{"from":"in_review","to":"in_progress"}`})
	if post(false) != 409 {
		t.Fatal("accepted a stale draft after rework")
	}
	fresh, err := h.reviewJournal(t.Context(), row, src)
	if err != nil || fresh.ReviewRound == 0 || fresh.Delivery != nil || fresh.Rev == in.Rev {
		t.Fatal("old delivery remains eligible for publication")
	}
	in.Rev = fresh.Rev
	if post(false) != 200 {
		t.Fatal("cannot stage a new delivery")
	}
	staged, err := h.reviewJournal(t.Context(), row, src)
	if err != nil || staged.Delivery == nil {
		t.Fatal("missing delivery")
	}
	staged.Result = "pending"
	if err = cfg.yunxiao.persist(id, &staged); err != nil {
		t.Fatal(err)
	}
	dbfx.Insert(t, "activity_log", testutil.Cols{"workspace_id": testWorkspaceID, "issue_id": uuidToString(id), "actor_type": "agent", "actor_id": pm, "action": "status_changed", "details": `{"from":"done","to":"in_progress"}`})
	if pending, err := h.reviewJournal(t.Context(), row, src); err != nil || pending.Result != "pending" {
		t.Fatal("replayed uncertain send")
	}
	staged.Result = "sent"
	if err = cfg.yunxiao.persist(id, &staged); err != nil {
		t.Fatal(err)
	}
	reopened, err := h.reviewJournal(t.Context(), row, src)
	if err != nil || reopened.Delivery != nil || reopened.Result != "" || len(reopened.Published) != 1 || reopened.Published[0].Delivery.Text != in.Draft.Text {
		t.Fatal("missing previous receipt")
	}
	in.Rev = reopened.Rev
	if post(false) != 409 {
		t.Fatal("reused published delivery")
	}
	in.Draft.Text = "Additional screens"
	if post(false) != 200 {
		t.Fatal("cannot stage supplement")
	}
	latest, err := h.reviewJournal(t.Context(), row, src)
	if err != nil || len(latest.Published) != 1 || latest.Delivery == nil || latest.Result != "" {
		t.Fatal("lost supplement")
	}
	in.Rev = latest.Rev
	in.Action = "clear"
	b.User.ID = "replacement"
	if err := cfg.yunxiao.save(b); err != nil {
		t.Fatal(err)
	}
	if post(false) != 409 {
		t.Fatal("account changed")
	}
}
