package figmadraft

import (
	_ "embed"
	"encoding/json"
	"errors"
	"math"
)

// A review may require a small change to a specific label, but granting
// another general edit batch would also allow new layers and content edits.
// A private, single-use receipt pins both the old and requested geometry.
type labelRepair struct {
	Node                                    string
	Text                                    string
	X, Y, Width, Height, FontSize, NewWidth float64
}

func (l labelRepair) code(g grant, copy freshCopy, in input) (string, error) {
	if len(in.Edits) != 1 || !g.SamePage || in.Node == g.SourceFrame || l.Node == in.Node || !copy.Nodes[l.Node] || l.Text == "" || l.Width <= 0 || l.NewWidth <= l.Width || l.NewWidth > l.X+l.Width {
		return "", errors.New("check the authorized label and bounds")
	}
	e := in.Edits[0]
	if e.Node != l.Node || e.Align != "RIGHT" || e.X == nil || e.Width == nil || *e.Width != l.NewWidth || math.Abs(*e.X-(l.X+l.Width-l.NewWidth)) > 0.001 || e.Y != nil || e.Height != nil || e.Duplicate || e.Into != "" || e.Text != nil || e.Visible != nil || len(e.Properties) != 0 {
		return "", errors.New("only the approved label x, width and RIGHT alignment may change")
	}
	raw, err := json.Marshal(map[string]any{"frame": in.Node, "page": g.Page, "marker": "Multica · " + copy.Key, "label": l})
	if err != nil {
		return "", err
	}
	literal, _ := json.Marshal(string(raw))
	return repairScript + "\nreturn await alignLabel(JSON.parse(" + string(literal) + "));", nil
}

//go:embed label_repair.js
var repairScript string
