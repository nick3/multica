package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/yunxiao"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type yxDraft struct {
	Kind       string `json:"kind"`
	Text       string `json:"text"`
	Figma      string `json:"figma"`
	Screenshot string `json:"screenshot"`
}
type yxImage struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// One encrypted journal per assignment. This opt-in workbench uses a single
// server and the same lock for account changes, approval and automatic writes.
type yxReceipt struct {
	Round    int64    `json:"round"`
	Last     string   `json:"last"`
	Remote   int64    `json:"remote"`
	Delivery *yxDraft `json:"delivery,omitempty"`
}

type yxJournal struct {
	Published   []yxReceipt `json:"published,omitempty"`
	ReviewRound int64       `json:"review_round,omitempty"`
	Account     string      `json:"account"`
	Version     int64       `json:"version"`
	Remote      int64       `json:"remote"`
	Rev         string      `json:"rev"`
	Start       string      `json:"start"`
	Result      string      `json:"result"`
	Last        string      `json:"last"`
	Error       string      `json:"error"`
	Proposal    *yxDraft    `json:"proposal"`
	Delivery    *yxDraft    `json:"delivery"`
}
type yxInput struct {
	Issue   string   `json:"issue"`
	Action  string   `json:"action"`
	Version int64    `json:"version"`
	Rev     string   `json:"rev"`
	Draft   *yxDraft `json:"draft"`
}

const maxYXImage = 5 << 20

func (cfg *PersonalWorkbench) writesEnabled() bool {
	return cfg != nil && cfg.yunxiao != nil && cfg.yunxiao.box != nil && cfg.writeback
}

func (s *yunxiaoStore) journalPath(id pgtype.UUID) string {
	return s.file + "." + uuidToString(id) + ".sync"
}
func (s *yunxiaoStore) journal(id pgtype.UUID, src sourceState) (yxJournal, error) {
	path := s.journalPath(id)
	data, err := os.ReadFile(path)
	var j yxJournal
	if err == nil {
		plain, e := s.box.OpenWithAAD(data, []byte(string(s.aad)+"/sync/"+uuidToString(id)))
		if e != nil || json.Unmarshal(plain, &j) != nil || j.Rev == "" {
			return j, errors.New("invalid journal")
		}
		if j.Account == src.Account && j.Version == src.Version {
			return j, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return j, err
	}
	return yxJournal{Account: src.Account, Version: src.Version, Remote: src.Version, Rev: fmt.Sprintf("%x", sha256.Sum256([]byte(src.Key+"/"+src.Account+fmt.Sprint(src.Version))))}, nil
}

// The input version can stay unchanged across several rounds of owner
// feedback. Fence both staged deliveries and open approval forms by round.
// Keep dispatch receipts and unrelated proposals. Called under the store lock.
func (h *Handler) reviewJournal(ctx context.Context, issue db.Issue, src sourceState) (yxJournal, error) {
	s := h.Workbench.yunxiao
	j, err := s.journal(issue.ID, src)
	if err != nil || (j.Result != "" && j.Result != "sent") {
		return j, err
	}
	returned, err := h.lastReviewReturn(ctx, issue)
	if err != nil || returned == nil || returned.UnixMicro() <= j.ReviewRound {
		return j, err
	}
	// Keep every confirmed receipt. Only a new post-acceptance round
	// can stage a supplement. Never retry a pending or uncertain send.
	if j.Result == "sent" {
		var reopened bool
		err = h.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM activity_log
			WHERE workspace_id=$1 AND issue_id=$2 AND action='status_changed'
			AND details->>'from'='done' AND details->>'to'='in_progress'
			AND created_at > to_timestamp($3::double precision / 1000000))`,
			issue.WorkspaceID, issue.ID, j.ReviewRound).Scan(&reopened)
		if err != nil || !reopened {
			return j, err
		}
		j.Published = append(j.Published, yxReceipt{Round: j.ReviewRound, Last: j.Last, Remote: j.Remote, Delivery: j.Delivery})
		j.Result = ""
	}
	j.ReviewRound = returned.UnixMicro()
	j.Delivery = nil
	if j.Proposal != nil && j.Proposal.Kind == "delivery" {
		j.Proposal = nil
	}
	err = s.persist(issue.ID, &j)
	return j, err
}

func (s *yunxiaoStore) persist(id pgtype.UUID, j *yxJournal) error {
	j.Rev = uuid.NewString()
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	sealed, err := s.box.SealWithAAD(data, []byte(string(s.aad)+"/sync/"+uuidToString(id)))
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.file), ".sync-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(sealed)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), s.journalPath(id))
}

// A status or delivery changes gmtModified without changing the approved
// product input. Never hide a subsequent external change from intake.
func (cfg *PersonalWorkbench) includeWriteVersions(raw json.RawMessage, account string) json.RawMessage {
	if !cfg.writesEnabled() || account == "" {
		return raw
	}
	var known map[string]int64
	if json.Unmarshal(raw, &known) != nil {
		return raw
	}
	for key, version := range known {
		j, err := cfg.yunxiao.journal(cfg.issueID(key), sourceState{Key: key, Account: account, Version: version})
		if err == nil && j.Remote > version {
			known[key] = j.Remote
		}
	}
	b, err := json.Marshal(known)
	if err != nil {
		return raw
	}
	return b
}

func (d *yxDraft) validate() bool {
	if d == nil {
		return false
	}
	d.Text = strings.TrimSpace(d.Text)
	if d.Text == "" || len(d.Text) > 24000 || strings.ContainsRune(d.Text, 0) {
		return false
	}
	switch d.Kind {
	case "status", "description":
		return d.Screenshot == "" && d.Figma == "" && (d.Kind != "status" || len(d.Text) <= 160)
	case "delivery", "comment":
		if d.Figma != "" {
			file, node, ok := draftTarget(d.Figma)
			if !ok {
				return false
			}
			d.Figma = "https://www.figma.com/design/" + file + "?node-id=" + strings.ReplaceAll(node, ":", "-")
		}
		if d.Screenshot != "" {
			_, err := util.ParseUUID(d.Screenshot)
			return err == nil
		}
		return true
	default:
		return false
	}
}
func (h *Handler) yxImages(ctx context.Context, issue db.Issue) ([]yxImage, error) {
	rows, err := h.Queries.ListAttachmentsByIssue(ctx, db.ListAttachmentsByIssueParams{IssueID: issue.ID, WorkspaceID: issue.WorkspaceID})
	if err != nil {
		return nil, err
	}
	var images []yxImage
	for _, a := range rows {
		if a.SizeBytes > 0 && a.SizeBytes <= maxYXImage && (a.ContentType == "image/png" || a.ContentType == "image/jpeg") {
			images = append(images, yxImage{uuidToString(a.ID), a.Filename})
		}
	}
	return images, nil
}
func (h *Handler) yxScreenshot(ctx context.Context, issue db.Issue, id string) ([]byte, error) {
	if id == "" {
		return nil, nil
	}
	bad := errors.New("invalid issue screenshot")
	k, err := util.ParseUUID(id)
	if err != nil || h.Storage == nil {
		return nil, bad
	}
	a, err := h.Queries.GetAttachmentByIDOnly(ctx, k)
	if err != nil || a.WorkspaceID != issue.WorkspaceID || a.IssueID != issue.ID || a.SizeBytes <= 0 || a.SizeBytes > maxYXImage || a.ContentType != "image/png" && a.ContentType != "image/jpeg" {
		return nil, bad
	}
	reader, err := h.Storage.GetReader(ctx, h.Storage.KeyFromURL(a.Url))
	if err != nil {
		return nil, bad
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, maxYXImage+1))
	if err != nil || int64(len(data)) != a.SizeBytes || http.DetectContentType(data) != a.ContentType {
		return nil, bad
	}
	return data, nil
}

func (h *Handler) yxLoad(ctx context.Context, id pgtype.UUID) (db.Issue, sourceState, yunxiaoBinding, error) {
	cfg := h.Workbench
	issue, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: cfg.workspace, ID: id})
	src, ok := cfg.sourceOf(issue)
	b, e := cfg.yunxiao.load()
	org, _, valid := strings.Cut(src.Key, "/")
	if err != nil || !ok || src.paused() || !valid || org != cfg.organization || issue.ParentIssueID.Valid || src.Account == "" || e != nil || b.Mode != "token" || b.User.ID != src.Account {
		return issue, src, b, errors.New("check current assignment")
	}
	p, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{WorkspaceID: cfg.workspace, ID: issue.ProjectID})
	if err != nil || p.ArchivedAt.Valid || p.Visibility != "private" || p.LeadType.String != "agent" || !p.LeadID.Valid || p.LeadID != cfg.products[issue.ProjectID].Lead {
		return issue, src, b, errors.New("check current product")
	}
	return issue, src, b, nil
}
func (cfg *PersonalWorkbench) yxAssigned(issue db.Issue) bool {
	return issue.Status == "in_progress" && issue.AssigneeType.String == "agent" && issue.AssigneeID.Valid && issue.AssigneeID == cfg.products[issue.ProjectID].Lead
}

// Persist the intent before sending. An uncertain result must not cause
// duplicate comments or attachments when the request or event is replayed.
func (h *Handler) yxSend(ctx context.Context, issue db.Issue, src sourceState, b yunxiaoBinding, j *yxJournal, d yxDraft) error {
	cfg := h.Workbench
	image, err := h.yxScreenshot(ctx, issue, d.Screenshot)
	if err != nil {
		j.Error = "check the selected issue screenshot"
		if e := cfg.yunxiao.persist(issue.ID, j); e != nil {
			return e
		}
		return err
	}
	switch d.Kind {
	case "start":
		if !cfg.yxAssigned(issue) || j.Start == "sent" {
			return errors.New("not a new dispatch")
		}
		j.Start = "pending"
	case "delivery":
		if issue.Status != "done" || j.Result != "" {
			return errors.New("check prior acceptance")
		}
		j.Result = "pending"
	default:
		j.Proposal = nil
	}
	j.Error = "pending"
	if err = cfg.yunxiao.persist(issue.ID, j); err != nil {
		return err
	}
	_, item, _ := strings.Cut(src.Key, "/")
	c := yunxiao.NewDirect(ctx, cfg.organization, b.User.ID, b.Token)
	defer c.Close()
	v, err := c.Write(yunxiao.WriteRequest{Space: src.Space, Item: item, Version: j.Remote, Kind: d.Kind, Text: d.Text, Figma: d.Figma, Image: image})
	if err != nil {
		j.Error = err.Error()
		slog.Warn("Yunxiao writeback not confirmed", "issue", uuidToString(issue.ID), "operation", d.Kind, "reason", j.Error)
	} else {
		if v > 0 {
			j.Remote = v
		}
		j.Error = ""
		j.Last = d.Kind + " · " + time.Now().UTC().Format(time.RFC3339)
		if d.Kind == "start" {
			j.Start = "sent"
		}
		if d.Kind == "delivery" {
			j.Result = "sent"
		}
		slog.Info("Yunxiao writeback confirmed", "issue", uuidToString(issue.ID), "operation", d.Kind)
	}
	if e := cfg.yunxiao.persist(issue.ID, j); e != nil {
		return e
	}
	return err
}

func (h *Handler) WorkbenchYunxiaoWriteback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	cfg := h.Workbench
	if !cfg.writesEnabled() || !h.FeatureFlags.IsEnabled(r.Context(), featureflags.PersonalWorkbench, false) {
		http.NotFound(w, r)
		return
	}
	var in yxInput
	get := r.Method == "GET"
	if get {
		in.Issue = r.URL.Query().Get("issue")
	} else {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF {
			writeError(w, 400, "invalid proposal")
			return
		}
	}
	proposal := in.Action == "propose"
	if proposal {
		root, src, ok := h.activeProductRequest(r)
		if !ok || root.ParentIssueID.Valid || in.Issue != "" || in.Version != src.Version || !in.Draft.validate() {
			writeError(w, 403, "active product lead and current version required")
			return
		}
		in.Issue = uuidToString(root.ID)
	} else if !h.hasWorkbenchAccess(r) || !get && !h.workbenchOwnerAction(r) {
		writeError(w, 403, "owner session required")
		return
	}
	id, err := util.ParseUUID(in.Issue)
	if err != nil {
		writeError(w, 400, "invalid issue")
		return
	}
	s := cfg.yunxiao
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := r.Context()
	issue, src, b, err := h.yxLoad(ctx, id)
	if err != nil {
		writeError(w, 409, "check current assignment")
		return
	}
	if !h.requireProjectVisible(w, r, uuidToString(cfg.workspace), issue.ProjectID, 404, "project not found") {
		return
	}
	j, err := h.reviewJournal(ctx, issue, src)
	if err != nil {
		writeError(w, 503, "check writeback storage")
		return
	}
	if get {
		images, e := h.yxImages(ctx, issue)
		if e != nil {
			writeError(w, 503, "check attachments")
			return
		}
		writeJSON(w, 200, struct {
			yxJournal
			Images []yxImage `json:"images"`
		}{j, images})
		return
	}
	if in.Version != src.Version || !proposal && in.Rev != j.Rev {
		writeError(w, 409, "refresh the current draft")
		return
	}
	if in.Action == "propose" || in.Action == "save" || in.Action == "confirm" {
		candidate := in.Draft
		if in.Action == "confirm" {
			candidate = j.Proposal
		}
		if !candidate.validate() {
			writeError(w, 400, "check text and Figma frame")
			return
		}
		for _, old := range j.Published {
			if old.Delivery != nil && *candidate == *old.Delivery {
				writeError(w, 409, "this delivery was already published")
				return
			}
		}
	}
	var send *yxDraft
	switch in.Action {
	case "propose":
		if !cfg.yxAssigned(issue) || j.Proposal != nil || j.Result != "" {
			writeError(w, 409, "review the existing proposal first")
			return
		}
		// A delivery is staged for the owner's normal acceptance, never
		// sent by the agent. The owner can edit or clear it in the issue.
		// Do not replace an already reviewed draft behind the owner's back.
		if in.Draft.Kind == "delivery" && j.Delivery == nil {
			if _, e := h.yxScreenshot(ctx, issue, in.Draft.Screenshot); e != nil {
				writeError(w, 400, "select an image attached to this issue")
				return
			}
			j.Delivery = in.Draft
		} else {
			j.Proposal = in.Draft
		}
	case "discard":
		j.Proposal = nil
	case "clear":
		j.Delivery = nil
	case "start":
		send = &yxDraft{Kind: "start"}
	case "confirm", "save":
		d := in.Draft
		if in.Action == "confirm" {
			d = j.Proposal
		}
		if !d.validate() {
			writeError(w, 400, "check text and Figma frame")
			return
		}
		if d.Kind == "delivery" {
			if j.Result != "" || issue.Status == "done" || issue.Status == "cancelled" {
				writeError(w, 409, "acceptance already processed")
				return
			}
			if _, e := h.yxScreenshot(ctx, issue, d.Screenshot); e != nil {
				writeError(w, 400, "select an image attached to this issue")
				return
			}
			j.Delivery = d
			j.Proposal = nil
		} else {
			send = d
		}
	default:
		writeError(w, 400, "unknown operation")
		return
	}
	if send != nil {
		err = h.yxSend(ctx, issue, src, b, &j, *send)
	} else {
		err = s.persist(id, &j)
	}
	if err != nil {
		writeError(w, 409, "verify the current source and prior writes")
		return
	}
	writeJSON(w, 200, map[string]bool{"acknowledged": true})
}

// Only the owner can accept a root issue. A child review, background status
// edit, model proposal or workflow cancellation must never publish a result.
func (h *Handler) yxAutomatic(r *http.Request, before string, row db.Issue) (sourceState, string) {
	cfg := h.Workbench
	if !cfg.writesEnabled() || row.ParentIssueID.Valid || before == row.Status || !h.FeatureFlags.IsEnabled(r.Context(), featureflags.PersonalWorkbench, false) {
		return sourceState{}, ""
	}
	src, ok := cfg.sourceOf(row)
	if !ok || src.Account == "" || src.paused() {
		return sourceState{}, ""
	}
	if (before == "" || before == "backlog") && cfg.yxAssigned(row) {
		return src, "start"
	}
	if before == "in_review" && row.Status == "done" && h.hasWorkbenchAccess(r) {
		return src, "delivery"
	}
	return sourceState{}, ""
}

func (h *Handler) yxTransition(r *http.Request, before string, row db.Issue) {
	cfg := h.Workbench
	src, action := h.yxAutomatic(r, before, row)
	if action == "" {
		return
	}
	go func() {
		s := cfg.yunxiao
		s.mu.Lock()
		defer s.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		issue, current, b, err := h.yxLoad(ctx, row.ID)
		if err != nil || current != src || issue.Status != row.Status {
			return
		}
		j, err := h.reviewJournal(ctx, issue, src)
		if err != nil {
			slog.Warn("check Yunxiao journal", "issue", uuidToString(issue.ID))
			return
		}
		var d yxDraft
		if action == "start" {
			if j.Start != "" {
				return
			}
			d.Kind = "start"
		} else {
			if j.Result != "" || (j.ReviewRound != 0 && j.Delivery == nil) {
				return
			}
			d = yxDraft{Kind: "delivery", Text: os.Getenv("MULTICA_YUNXIAO_ACCEPT_TEXT")}
			if d.Text == "" {
				d.Text = "The completed work has been accepted by the owner."
			}
			if j.Delivery != nil {
				d = *j.Delivery
			}
		}
		if err := h.yxSend(ctx, issue, src, b, &j, d); err != nil {
			slog.Warn("check Yunxiao delivery", "issue", uuidToString(issue.ID), "operation", d.Kind)
		}
	}()
}
