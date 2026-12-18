package figmadraft

import (
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
)

//go:embed flow.js
var flowScript string

// A storyboard is additive and does not grant edit access to any page node.
// Bind retries to the assignment and name even if the payload was regenerated.
func flowCode(g grant, in input) (string, error) {
	if !g.SamePage || g.Page != g.SourcePage || g.File != in.File || g.SourceFrame != in.Node || g.Issue == "" || len(in.Edits) != 0 || len(in.Name) > 160 || strings.TrimSpace(in.Name) == "" || !json.Valid([]byte(in.Layout)) {
		return "", errors.New("use the assigned source, a flow name and a JSON layout on its approved page")
	}
	key := copyKey(g, input{File: in.File, Node: in.Node, Name: in.Name})
	opts, err := json.Marshal(map[string]any{"page": g.Page, "node": in.Node, "file": in.File, "title": strings.TrimSpace(g.Identifier + " " + in.Name), "marker": "Multica flow · " + key, "layout": json.RawMessage(in.Layout)})
	if err != nil {
		return "", err
	}
	literal, _ := json.Marshal(string(opts))
	return flowScript + "\nreturn await createFlow(JSON.parse(" + string(literal) + "));", nil
}
