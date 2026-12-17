package handler

import (
	"encoding/json"
	"net/http"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Ordinary settings saves may send an older copy of the whole JSON object.
// Keep the owner's dispatch choice even when another tab saves preferences.
func (h *Handler) updateWorkspaceSettings(r *http.Request, params db.UpdateWorkspaceParams) (db.Workspace, error) {
	ctx := r.Context()
	if h.Workbench == nil || h.Workbench.workspace != params.ID || params.Settings == nil {
		return h.Queries.UpdateWorkspace(ctx, params)
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.Workspace{}, err
	}
	defer tx.Rollback(ctx)
	var settings []byte
	err = tx.QueryRow(ctx, `SELECT ($2::jsonb - 'workbench_dispatch') ||
        CASE WHEN settings ? 'workbench_dispatch'
        THEN jsonb_build_object('workbench_dispatch',settings->'workbench_dispatch')
        ELSE '{}'::jsonb END FROM workspace WHERE id=$1 FOR NO KEY UPDATE`, params.ID, params.Settings).Scan(&settings)
	if err != nil {
		return db.Workspace{}, err
	}
	params.Settings = settings
	ws, err := h.Queries.WithTx(tx).UpdateWorkspace(ctx, params)
	if err != nil {
		return db.Workspace{}, err
	}
	return ws, tx.Commit(ctx)
}

// Only the owner can opt the current automation into model-based dispatch.
// Pin the choice to its ID: replacing it must start with inbox-only intake.
func (h *Handler) SetWorkbenchDispatch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.workbenchOwnerAction(r) || !h.Workbench.pilot.Valid {
		writeError(w, http.StatusForbidden, "use the owner's workbench")
		return
	}
	cfg := h.Workbench
	var req struct {
		Pilot   string `json:"autopilot_id"`
		Enabled *bool  `json:"enabled"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil || req.Enabled == nil || req.Pilot != uuidToString(cfg.pilot) {
		writeError(w, http.StatusBadRequest, "confirm the current automation")
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err == nil {
		defer tx.Rollback(ctx)
		_, err = tx.Exec(ctx, `UPDATE workspace SET settings=CASE WHEN $2::boolean THEN
            jsonb_set(COALESCE(settings,'{}'::jsonb),'{workbench_dispatch}',to_jsonb($3::text))
            ELSE settings - 'workbench_dispatch' END, updated_at=now() WHERE id=$1`, cfg.workspace, *req.Enabled, req.Pilot)
		if err == nil {
			err = tx.Commit(ctx)
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save dispatch setting")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": *req.Enabled})
}

func (h *Handler) dispatchEnabled(r *http.Request) bool {
	workspace, err := h.Queries.GetWorkspace(r.Context(), h.Workbench.workspace)
	var settings struct {
		Pilot string `json:"workbench_dispatch"`
	}
	return err == nil && json.Unmarshal(workspace.Settings, &settings) == nil && settings.Pilot == uuidToString(h.Workbench.pilot)
}

// The current run needs identifiers and high-water marks only. Project
// visibility still applies, including if access was removed since setup.
func (h *Handler) WorkbenchIntakePlan(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if _, ok := h.intakeTask(r); !ok {
		writeError(w, http.StatusForbidden, "not an authorized intake run")
		return
	}
	cfg := h.Workbench
	hidden, ok := h.requestHiddenProjects(w, r, uuidToString(cfg.workspace))
	if !ok {
		return
	}
	routes := map[string]workbenchRoute{}
	for key, route := range cfg.routes {
		if hidden.CanSeeProject(route.Project) {
			routes[key] = route
		}
	}
	ctx := r.Context()
	products := make(map[string][]string)
	for id, product := range cfg.products {
		if hidden.CanSeeProject(id) {
			products[uuidToString(id)] = product.Hints
		}
	}
	if len(cfg.products) > 0 && (!hidden.CanSeeProject(cfg.inbox) || len(products) != len(cfg.products)) {
		writeError(w, 403, "check access to all product inboxes")
		return
	}
	binding, err := cfg.yunxiao.load()
	if err != nil {
		writeError(w, 409, "check the Yunxiao connection")
		return
	}
	if binding.Mode == "paused" {
		writeJSON(w, 200, map[string]any{"autopilot_id": cfg.pilot, "yunxiao_paused": true, "known": map[string]any{}, "tracked": map[string]any{}})
		return
	}
	var known, tracked json.RawMessage
	tx, err := h.TxStarter.Begin(ctx)
	if err == nil {
		err = tx.QueryRow(ctx, `SELECT coalesce(jsonb_object_agg(i.metadata->>'workbench.source',
            greatest(i.metadata->'workbench.version',i.metadata->'workbench.observed')),'{}'),
            coalesce(jsonb_object_agg(i.metadata->>'workbench.source',jsonb_build_object(
                'account',coalesce(i.metadata->>'workbench.account',''),'space',i.metadata->>'workbench.space','project_id',i.project_id,
                'availability',coalesce(i.metadata->>'workbench.availability','open'),
                'finished',i.status IN ('done','cancelled'))),'{}')
            FROM issue i JOIN project p ON p.id=i.project_id AND p.workspace_id=i.workspace_id
            WHERE i.workspace_id=$1 AND p.archived_at IS NULL AND p.visibility='private'
            AND NOT(p.id=ANY(COALESCE($2::uuid[],'{}'))) AND i.metadata->>'workbench.source' IS NOT NULL`, cfg.workspace, hidden.Param()).Scan(&known, &tracked)
		_ = tx.Rollback(ctx)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read intake versions")
		return
	}
	known = cfg.includeWriteVersions(known, binding.User.ID)
	writeJSON(w, http.StatusOK, map[string]any{"yunxiao_account": binding.User.ID, "autopilot_id": cfg.pilot, "auto_dispatch": h.dispatchEnabled(r), "routes": routes, "known": known, "tracked": tracked,
		"organization": cfg.organization, "products": products, "inbox": cfg.inbox})
}
