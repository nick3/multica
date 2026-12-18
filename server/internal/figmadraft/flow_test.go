package figmadraft

import (
	"strings"
	"testing"
)

func TestFlowRequiresAssignedSource(t *testing.T) {
	g := grant{File: "demo", Page: "1:1", SourcePage: "1:1", SourceFrame: "2:2", SamePage: true, Issue: "current"}
	in := input{File: "demo", Node: "2:2", Name: "states", Layout: `{"screens":[]}`}
	code, err := flowCode(g, in)
	if err != nil || !strings.Contains(code, "return await createFlow(JSON.parse(") {
		t.Fatal("missing bound script")
	}
	for _, mutate := range []func(*input){
		func(i *input) { i.Node = "2:1" },
		func(i *input) { i.File = "other" },
		func(i *input) { i.Layout = "no" },
		func(i *input) { i.Edits = []edit{{Node: "2:2"}} },
	} {
		other := in
		mutate(&other)
		if _, err := flowCode(g, other); err == nil {
			t.Fatal("unexpected permission")
		}
	}
	g.SamePage = false
	if _, err := flowCode(g, in); err == nil {
		t.Fatal("wrong page")
	}
}
