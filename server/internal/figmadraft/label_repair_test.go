package figmadraft

import "testing"

func TestLabelRepair(t *testing.T) {
	g := grant{SamePage: true, SourceFrame: "1:1", Page: "1:0"}
	l := labelRepair{Node: "2:2", Text: "Time", X: 120, Y: 20, Width: 80, Height: 20, FontSize: 14, NewWidth: 100}
	f := freshCopy{Nodes: map[string]bool{"2:2": true}}
	x, w := 100., 100.
	e := edit{Node: l.Node, X: &x, Width: &w, Align: "RIGHT"}
	in := input{Node: "2:1", Edits: []edit{e}}
	if _, err := l.code(g, f, in); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*edit){
		func(v *edit) { v.Node = g.SourceFrame },
		func(v *edit) { v.Duplicate = true },
		func(v *edit) { v.Align = "" },
		func(v *edit) { v.Text = &l.Text },
		func(v *edit) { v.Height = &l.Height },
		func(v *edit) { v.Width = &l.Width },
		func(v *edit) { v.X = &l.X },
		func(v *edit) { v.Y = &l.Y },
	} {
		in.Edits[0] = e
		mutate(&in.Edits[0])
		if _, err := l.code(g, f, in); err == nil {
			t.Fatalf("unexpected permission for %+v", in.Edits)
		}
	}
	in.Edits = []edit{e, e}
	if _, err := l.code(g, f, in); err == nil {
		t.Fatal("multiple edits allowed")
	}
	in.Node = g.SourceFrame
	in.Edits = []edit{e}
	if _, err := l.code(g, f, in); err == nil {
		t.Fatal("original allowed")
	}
}
