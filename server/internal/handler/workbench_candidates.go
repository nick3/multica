package handler

import (
	"encoding/json"
	"net/http"
	"strings"
)

type workbenchCandidate struct {
	Source  string `json:"source"`
	Name    string `json:"space_name"`
	Version int64  `json:"updated"`
}

// The daemon pins the items before invoking the model. Repeating an identical
// registration is safe; the active run cannot later expand its import set.
func (h *Handler) SetWorkbenchCandidates(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	task, _ := h.intakeTask(r)
	if task == nil || !task.ID.Valid || len(h.Workbench.products) == 0 || !h.dispatchEnabled(r) {
		writeError(w, 403, "use the active dispatch automation")
		return
	}
	var inputs []workbenchCandidate
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&inputs) != nil || len(inputs) == 0 {
		writeError(w, 400, "provide new assignments")
		return
	}
	items := make(map[string]workbenchCandidate, len(inputs))
	for _, candidate := range inputs {
		space, id, ok := strings.Cut(candidate.Source, "/")
		if !ok || !sourcePart.MatchString(space) || !sourcePart.MatchString(id) || candidate.Version <= 0 || strings.TrimSpace(candidate.Name) == "" || len(candidate.Name) > 1024 || items[id].Version != 0 {
			writeError(w, 400, "invalid or repeated candidate")
			return
		}
		items[id] = candidate
	}
	raw, _ := json.Marshal(items)
	var ok bool
	err := h.DB.QueryRow(r.Context(), `UPDATE agent_task_queue
   SET context=jsonb_set(coalesce(context,'{}'::jsonb),'{workbench_candidates}',$2::jsonb)
   WHERE id=$1 AND agent_id=$3 AND status='running' AND autopilot_run_id=$4
     AND (context->'workbench_candidates' IS NULL OR context->'workbench_candidates'=$2::jsonb)
   RETURNING true`, task.ID, raw, task.AgentID, task.AutopilotRunID).Scan(&ok)
	if err != nil || !ok {
		writeError(w, 409, "candidate set changed or the run ended")
		return
	}
	writeJSON(w, 200, map[string]int{"count": len(items)})
}

func allowsCandidate(raw []byte, in workbenchIntakeRequest) bool {
	var ctx struct {
		Items map[string]workbenchCandidate `json:"workbench_candidates"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &ctx) != nil {
		return false
	}
	// Inbox-only scans and high-water updates happen before the model starts.
	if ctx.Items == nil {
		return !in.Dispatch
	}
	candidate, ok := ctx.Items[in.Item]
	return ok && candidate.Name == in.Name && candidate.Source == in.Space+"/"+in.Item && candidate.Version == in.Updated && in.Availability == ""
}
