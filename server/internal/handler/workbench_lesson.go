package handler

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const lessonKey = "workbench.lessons"

type lessonRequest struct {
	Version  int64  `json:"version"`
	Revision int64  `json:"revision"`
	Lesson   string `json:"lesson"`
	Pending  string `json:"pending,omitempty"`
}

type productLesson struct {
	lessonRequest
	Project string `json:"project_id"`
	Edition string `json:"edition"`
	School  string `json:"school,omitempty"`
	Scope   string `json:"scope_fingerprint"`
}

func scopeFingerprint(issue db.Issue) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(scopeText(issue))))
}

func lessonHistory(issue db.Issue) ([]productLesson, error) {
	raw, _ := parseIssueMetadata(issue.Metadata)[lessonKey].(string)
	if raw == "" {
		return nil, nil
	}
	var history []productLesson
	err := json.Unmarshal([]byte(raw), &history)
	return history, err
}

func currentLesson(issue db.Issue, scope productScope) (productLesson, bool) {
	entries, err := lessonHistory(issue)
	if err != nil || len(entries) == 0 || scope.Edition == "" {
		return productLesson{}, false
	}
	note := entries[len(entries)-1]
	return note, note.Project == scope.Project && note.Version == scope.Version && note.Scope == scopeFingerprint(issue)
}

// A PM records an observation, never an approval. Keep superseded revisions
// on the source issue. The latest note is bound to the exact scope reviewed,
// without changing the scope string that identifies an approved design.
func (h *Handler) RecordWorkbenchLesson(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a, ok := h.memoryAssignment(w, r, true)
	if !ok {
		return
	}
	var in lessonRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF {
		writeError(w, 400, "invalid product note")
		return
	}
	in.Lesson, in.Pending = strings.TrimSpace(in.Lesson), strings.TrimSpace(in.Pending)
	if in.Lesson == "" || len(in.Lesson) > 1800 || len(in.Pending) > 900 || in.Revision <= 0 || in.Version <= 0 || strings.ContainsRune(in.Lesson+in.Pending, 0) {
		writeError(w, 400, "include a short lesson, source version and issue revision")
		return
	}
	if a.scope.Edition == "" || in.Version != a.source.Version {
		writeError(w, 409, "record the current edition first")
		return
	}
	ctx := r.Context()
	changed := false
	result, err := wakeupWrite(h, r, func(q *db.Queries) (db.Issue, error) {
		if productIssue(a.issue) {
			if _, err := q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{ID: a.issue.ParentIssueID, WorkspaceID: a.issue.WorkspaceID}); err != nil {
				return db.Issue{}, err
			}
		}
		row, err := q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{ID: a.issue.ID, WorkspaceID: a.issue.WorkspaceID})
		if err != nil {
			return row, err
		}
		source, active := h.Workbench.productSource(ctx, q, row)
		_, coordinating := discussionOf(row)
		if !active || coordinating || source.paused() || source.Key != a.source.Key || source.Version != in.Version || row.Status != "in_progress" || row.AssigneeType.String != "agent" || row.AssigneeID != a.library.Lead || row.ProjectID != a.library.Project || scopeText(row) != scopeText(a.issue) {
			return row, errors.New("assignment changed")
		}
		history, err := lessonHistory(row)
		if err != nil {
			return row, err
		}
		note := productLesson{lessonRequest: in, Project: a.scope.Project, Edition: a.scope.Edition, School: a.scope.School, Scope: scopeFingerprint(row)}
		if len(history) > 0 {
			last := history[len(history)-1]
			last.Revision = in.Revision
			if note == last {
				return row, nil
			}
		}
		if row.Revision != in.Revision {
			return row, errors.New("stale note")
		}
		raw, err := json.Marshal(append(history, note))
		if err != nil {
			return row, err
		}
		value, _ := json.Marshal(string(raw))
		if _, err = q.SetIssueMetadataKey(ctx, db.SetIssueMetadataKeyParams{ID: row.ID, WorkspaceID: row.WorkspaceID, Key: lessonKey, Value: value}); err != nil {
			return row, err
		}
		changed = true
		return q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: row.ID, WorkspaceID: row.WorkspaceID})
	})
	if err != nil {
		writeError(w, 409, "re-read the assignment, scope and latest product note before merging")
		return
	}
	if changed {
		ws := uuidToString(result.WorkspaceID)
		actor, id := h.resolveActor(r, requestUserID(r), ws)
		h.publish(protocol.EventIssueUpdated, ws, actor, id, map[string]any{"issue": issueToResponse(result, h.getIssuePrefix(ctx, result.WorkspaceID))})
	}
	writeJSON(w, 200, map[string]any{"issue_id": result.ID, "version": in.Version, "revision": result.Revision, "changed": changed, "status": "suggestion"})
}
