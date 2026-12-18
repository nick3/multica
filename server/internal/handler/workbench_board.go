package handler

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/multica-ai/multica/server/internal/logger"
)

// Read in a single snapshot, including the parent links. The workbench is
// only a view: no shadow issues, poller, cached task status or write queue.
// Filter *before* linking children and joining discussions or run activity.
// Keep credentials, agent instructions and run transcripts out of the view.
const workbenchBoardQuery = `
WITH projects AS MATERIALIZED (
    SELECT p.id, p.title, p.workflow_id, p.lead_type, p.lead_id, p.id=ANY($7::uuid[]) AS product
    FROM project p
    WHERE p.workspace_id=$1 AND p.archived_at IS NULL
      AND NOT (p.id = ANY(COALESCE($3::uuid[], '{}')))
), libraries AS MATERIALIZED (
    SELECT p.id::text AS project_id,d.folder_id,d.id AS home_id
    FROM projects p JOIN doc d ON d.workspace_id=$1 AND d.owner_id=$2 AND d.visibility='private'
        AND d.id::text=($8::jsonb->p.id::text->>'home') AND d.folder_id::text=($8::jsonb->p.id::text->>'folder')
    WHERE p.product AND p.lead_type='agent' AND p.lead_id::text=($8::jsonb->p.id::text->>'lead')
), visible AS MATERIALIZED (
    SELECT i.id, i.number, i.title, i.status, i.priority, i.project_id, i.parent_issue_id,
           i.assignee_type, i.assignee_id, i.revision, i.last_activity_at, i.updated_at,
           i.metadata->>'workbench.product' AS product_parent, i.metadata->>'workbench.draft' AS draft,
           CASE WHEN pg_input_is_valid(i.metadata->>'workbench.collaboration','jsonb')
                THEN (i.metadata->>'workbench.collaboration')::jsonb END AS discussion,
           i.metadata->>'workbench.space_name' AS space_name, i.metadata->>'workbench.scope' AS product_scope,
           CASE WHEN pg_input_is_valid(i.metadata->>'workbench.lessons','jsonb')
                THEN (i.metadata->>'workbench.lessons')::jsonb -> -1 END AS note,
           i.metadata->'workbench.source' AS source, i.metadata->'workbench.version' AS version,
           i.metadata->'workbench.observed' AS observed, i.metadata->>'workbench.availability' AS availability,
           CASE WHEN i.status='in_review' AND i.assignee_id IS NULL THEN left(i.metadata->>'review_question',320) END AS pending_question
    FROM issue i
    WHERE i.workspace_id=$1 AND (i.project_id IS NULL OR i.project_id IN (SELECT id FROM projects))
), team AS MATERIALIZED (
    SELECT a.id, a.name, a.status, a.max_concurrent_tasks,
           COALESCE(rt.status='online',false) AS online, activity.running, activity.queued,
           (SELECT count(*) FROM agent_mcp_server m WHERE m.agent_id=a.id AND m.enabled) AS connections
    FROM agent a LEFT JOIN agent_runtime rt ON rt.id=a.runtime_id AND rt.workspace_id=a.workspace_id
    LEFT JOIN LATERAL (
        SELECT count(*) FILTER (WHERE t.status IN ('dispatched','running')) AS running,
               count(*) FILTER (WHERE t.status IN ('queued','deferred')) AS queued
        FROM agent_task_queue t
        WHERE t.agent_id=a.id AND t.status IN ('queued','dispatched','running','deferred')
          AND (t.issue_id IS NULL OR t.issue_id IN (SELECT id FROM visible))
    ) activity ON true
    WHERE a.workspace_id=$1 AND a.archived_at IS NULL AND a.owner_id=$2
), cards AS (
    SELECT i.id, $4::text || '-' || i.number AS identifier, i.title, i.status, i.priority,
           COALESCE(s.category,'started') AS category,
           i.project_id, parent.id AS parent_id, i.assignee_type, i.assignee_id,
           COALESCE(i.assignee_type='member' AND i.assignee_id=$2,false) AS mine,
           i.revision, i.source, i.version, i.observed, i.availability, q.status AS run_status,
           COALESCE(parent.status='in_progress' AND i.assignee_type='agent' AND parent.assignee_type='agent'
             AND i.assignee_id<>parent.assignee_id AND parent.project_id=i.project_id
             AND i.product_scope=parent.product_scope AND i.product_scope<>''
             AND s.category='started' AND parent.draft IS NULL, false) AS waiting_draft,
           i.space_name, i.product_scope, CASE WHEN parent.id::text=i.product_parent THEN i.product_parent END AS product_parent,
           CASE WHEN i.note->>'scope_fingerprint'=encode(sha256(convert_to(i.product_scope,'UTF8')),'hex')
                AND i.note->>'project_id'=i.project_id::text AND i.note->'version'=i.version
                AND i.project_id::text IN (SELECT project_id FROM libraries)
                THEN jsonb_build_object('lesson',i.note->>'lesson','pending',i.note->>'pending') END AS product_note,
           i.discussion->'version' AS collaboration_version,
           i.discussion->>'phase' AS collaboration, turn.id AS turn_project,
           CASE WHEN i.discussion IS NOT NULL THEN (SELECT jsonb_agg(p.id) FROM projects p
                 WHERE i.discussion->'members' ? p.id::text) END AS participants,
           coalesce(i.source IS NOT NULL AND i.status='backlog' AND i.project_id=$6::uuid,false) AS needs_product,
           question.id AS question_id,
           CASE WHEN i.discussion->>'phase'='decision' THEN i.discussion->>'dispute'
                ELSE COALESCE(left(question.content,320), i.pending_question) END AS question,
           encode(sha256(convert_to(i.source::text,'UTF8')),'hex') AS source_hash,
           greatest(i.last_activity_at,i.updated_at,q.created_at,q.started_at,q.completed_at) AS updated_at
    FROM visible i
    LEFT JOIN visible parent ON parent.id=i.parent_issue_id
    LEFT JOIN issue_status s ON s.workspace_id=$1 AND s.key=i.status
    LEFT JOIN projects turn ON turn.id::text=i.discussion->>'turn' AND turn.product
    LEFT JOIN LATERAL (
        SELECT t.status, t.created_at, t.started_at, t.completed_at FROM agent_task_queue t
        WHERE t.issue_id=i.id AND t.agent_id=COALESCE(turn.lead_id,i.assignee_id) AND i.assignee_type='agent'
        ORDER BY (t.status IN ('queued','dispatched','running','waiting_local_directory','deferred')) DESC,
                 t.created_at DESC, t.id DESC LIMIT 1
    ) q ON true
    LEFT JOIN LATERAL (
        -- The UI can reply at the root while an agent replies several levels
        -- down. Keep deleted ancestors for linkage, but never count their text.
        WITH RECURSIVE thread(id,root_id) AS (
            SELECT c.id,c.id FROM comment c
            WHERE c.workspace_id=$1 AND c.issue_id=i.id AND c.parent_id IS NULL
            UNION ALL
            SELECT c.id,t.root_id FROM thread t JOIN comment c ON c.parent_id=t.id
            WHERE c.workspace_id=$1 AND c.issue_id=i.id
        ), answers AS (
            SELECT t.root_id,max(reply.created_at) AS answered_at
            FROM thread t JOIN comment reply ON reply.id=t.id
            WHERE reply.author_type='member' AND reply.author_id=$2 AND reply.deleted_at IS NULL
            GROUP BY t.root_id
        )
        SELECT c.id,c.content FROM comment c
        LEFT JOIN thread t ON t.id=c.id
        LEFT JOIN answers a ON a.root_id=t.root_id
        WHERE c.workspace_id=$1 AND c.issue_id=i.id AND c.author_type='agent'
          AND c.resolved_at IS NULL AND c.deleted_at IS NULL AND c.question_answered_at IS NULL
          AND strpos(c.content,'(mention://member/' || $2::uuid::text || ')')>0
          AND (a.answered_at IS NULL OR a.answered_at<=c.created_at)
        ORDER BY c.created_at DESC, c.id DESC LIMIT 1
    ) question ON true
), automations AS (
    SELECT a.id,a.title,a.status,a.assignee_id,a.execution_mode,a.last_run_at,a.id=$5 AS intake,
        (SELECT min(t.next_run_at) FROM autopilot_trigger t WHERE t.autopilot_id=a.id AND t.enabled AND t.kind='schedule') AS next_run_at,
        (SELECT r.status FROM autopilot_run r WHERE r.autopilot_id=a.id ORDER BY r.triggered_at DESC,r.id DESC LIMIT 1) AS last_status
    FROM autopilot a WHERE a.workspace_id=$1 AND a.created_by_type='member' AND a.created_by_id=$2 AND a.status<>'archived'
      AND (a.project_id IS NULL OR a.project_id IN (SELECT id FROM projects))
), folders AS (
    SELECT f.id,f.title,l.home_id FROM doc_folder f LEFT JOIN libraries l ON l.folder_id=f.id
    WHERE f.workspace_id=$1 AND f.owner_id=$2 AND f.visibility='private' AND f.parent_id IS NULL
)
SELECT jsonb_build_object(
    'auto_dispatch',COALESCE((SELECT settings->>'workbench_dispatch' FROM workspace WHERE id=$1)=$5::uuid::text,false),
    'cards',COALESCE((SELECT jsonb_agg(cards ORDER BY updated_at DESC,id) FROM cards),'[]'),
    'projects',COALESCE((SELECT jsonb_agg(projects ORDER BY title,id) FROM projects),'[]'),
    'agents',COALESCE((SELECT jsonb_agg(team ORDER BY name,id) FROM team),'[]'),
    'automations',COALESCE((SELECT jsonb_agg(automations ORDER BY intake DESC,title,id) FROM automations),'[]'),
    'folders',COALESCE((SELECT jsonb_agg(folders ORDER BY title,id) FROM folders),'[]')
)`

func (h *Handler) WorkbenchBoard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !h.hasWorkbenchAccess(r) {
		writeError(w, http.StatusForbidden, "workbench unavailable")
		return
	}
	cfg := h.Workbench
	hidden, ok := h.requestHiddenProjects(w, r, uuidToString(cfg.workspace))
	if !ok {
		return
	}
	ctx := r.Context()
	prefix := h.getIssuePrefix(ctx, cfg.workspace)
	products := make([]string, 0, len(cfg.products))
	libraries := map[string]map[string]string{}
	for id, product := range cfg.products {
		products = append(products, uuidToString(id))
		if book := product.library; book != nil {
			libraries[uuidToString(id)] = map[string]string{"folder": uuidToString(book.Folder), "home": uuidToString(book.Home), "lead": uuidToString(product.Lead)}
		}
	}
	var data json.RawMessage
	tx, err := h.TxStarter.Begin(ctx)
	if err == nil {
		defer tx.Rollback(ctx)
		err = tx.QueryRow(ctx, workbenchBoardQuery, cfg.workspace, cfg.owner, hidden.Param(), prefix, cfg.pilot, cfg.inbox, products, libraries).Scan(&data)
	}
	if err != nil {
		if writeQueryCancellation(w, r, err) {
			return
		}
		slog.Warn("read workbench", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to load workbench")
		return
	}
	writeJSON(w, http.StatusOK, data)
}
