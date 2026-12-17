package handler

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The local owner selects excerpts, provenance and applicability. The
// corresponding native private documents remain the source of truth. No
// task can select a library path, supply a doc ID or promote its own notes.
type productLibrary struct {
	Project pgtype.UUID        `json:"project_id"`
	Lead    pgtype.UUID        `json:"lead_id"`
	Folder  pgtype.UUID        `json:"folder_id"`
	Home    pgtype.UUID        `json:"home_id"`
	Entries []productReference `json:"entries"`
}

type productReference struct {
	Code     string `json:"code"`
	Title    string `json:"title"`
	Edition  string `json:"edition"`
	School   string `json:"school,omitempty"`
	Status   string `json:"status"`
	Version  string `json:"version"`
	Document string `json:"document_id,omitempty"`
	Source   string `json:"source"`
	Excerpt  string `json:"excerpt"`
	Pending  string `json:"pending,omitempty"`
	Revision int64  `json:"revision"`
	score    int
}

func loadProductLibrary(p workbenchProduct) *productLibrary {
	if !filepath.IsAbs(p.LibraryPath) {
		return nil
	}
	data, err := os.ReadFile(p.LibraryPath)
	var book productLibrary
	if err != nil || json.Unmarshal(data, &book) != nil || book.Project != p.Project || book.Lead != p.Lead || !book.Folder.Valid || !book.Home.Valid {
		return nil
	}
	seen := map[string]bool{}
	for _, entry := range book.Entries {
		shared := entry.Edition == "general" && entry.School == ""
		if (!shared && !validEdition(entry.Edition, entry.School)) || entry.Code == "" || seen[entry.Code] ||
			entry.Title == "" || entry.Source == "" || entry.Version == "" || entry.Document == "" ||
			entry.Excerpt == "" || len(entry.Excerpt) > 4096 ||
			!slices.Contains([]string{"confirmed", "reference", "pending", "suggestion"}, entry.Status) {
			return nil
		}
		seen[entry.Code] = true
	}
	return &book
}

func (cfg *PersonalWorkbench) hasProductLibrary(workspace, agent pgtype.UUID) bool {
	if cfg == nil || cfg.workspace != workspace {
		return false
	}
	for _, product := range cfg.products {
		if product.Lead == agent && product.library != nil {
			return true
		}
	}
	return false
}

func (ref productReference) applies(scope productScope) bool {
	return ref.Edition == "general" || ref.Edition == scope.Edition && ref.School == scope.School
}

func (h *Handler) libraryReferences(ctx context.Context, book *productLibrary, scope productScope) ([]productReference, []string, error) {
	cfg := h.Workbench
	folder, err := h.Queries.GetDocFolder(ctx, db.GetDocFolderParams{WorkspaceID: cfg.workspace, ID: book.Folder})
	if err != nil || folder.OwnerID != cfg.owner || folder.Visibility != "private" {
		return nil, nil, errors.New("check private folder")
	}
	rows, err := h.DB.Query(ctx, `SELECT id, content, revision FROM doc
 WHERE workspace_id=$1 AND owner_id=$2 AND folder_id=$3 AND visibility='private'`, cfg.workspace, cfg.owner, book.Folder)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	docs := map[string]db.Doc{}
	for rows.Next() {
		var doc db.Doc
		if err = rows.Scan(&doc.ID, &doc.Content, &doc.Revision); err != nil {
			return nil, nil, err
		}
		docs[uuidToString(doc.ID)] = doc
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	if _, ok := docs[uuidToString(book.Home)]; !ok {
		return nil, nil, errors.New("check private home")
	}
	var out []productReference
	var stale []string
	for _, ref := range book.Entries {
		if !ref.applies(scope) {
			continue
		}
		doc, ok := docs[ref.Document]
		// Unrelated edits can shift a paragraph. Changed, moved out or
		// ambiguous excerpts need re-verification, never a stale citation.
		if !ok || strings.Count(doc.Content, ref.Excerpt) != 1 {
			stale = append(stale, ref.Code)
			continue
		}
		ref.Revision = doc.Revision
		out = append(out, ref)
	}
	return out, stale, nil
}

// Use overlapping pairs for unsegmented text and whole words for other
// scripts. Keep a separate result budget for rules and recent work.
func referenceTerms(text string) map[string]bool {
	terms := map[string]bool{}
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		start := 0
		chars := []rune(word)
		for i, r := range chars {
			if !unicode.Is(unicode.Han, r) {
				continue
			}
			if i > start {
				terms[string(chars[start:i])] = true
			}
			if i > 0 && unicode.Is(unicode.Han, chars[i-1]) {
				terms[string(chars[i-1:i+1])] = true
			}
			start = i + 1
		}
		if len(chars) > start {
			terms[string(chars[start:])] = true
		}
	}
	return terms
}

func relevantReferences(pool []productReference, subject, context map[string]bool, limit int) []productReference {
	found := make([]productReference, 0)
	best := 0
	for _, ref := range pool {
		if subject[strings.ToLower(ref.Code)] {
			ref.score += 100
		}
		contextScore := 0
		for term := range referenceTerms(ref.Title) {
			switch {
			case subject[term]:
				ref.score += 10
			case context[term]:
				contextScore += 3
			}
		}
		for term := range referenceTerms(ref.Excerpt + " " + ref.Pending) {
			switch {
			case subject[term]:
				ref.score += 3
			case context[term]:
				contextScore++
			}
		}
		ref.score += min(6, contextScore)
		if ref.score > 0 {
			found = append(found, ref)
			best = max(best, ref.score)
		}
	}
	// A single incidental match in a long description shouldn't displace a
	// module hit. For a short explicit query a body-only match still counts.
	found = slices.DeleteFunc(found, func(r productReference) bool { return r.score < 3 || r.score*4 < best })
	slices.SortStableFunc(found, func(a, b productReference) int { return b.score - a.score })
	return found[:min(len(found), limit)]
}
