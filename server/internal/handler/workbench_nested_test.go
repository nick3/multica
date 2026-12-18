package handler

import (
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestWorkbenchNestedReplies(t *testing.T) {
	seedTestCatalog(t)
	project := dbfx.Project(t, "Visible", testutil.Cols{"visibility": "private"})
	addProjectMemberRow(t, project, testUserID)
	h := useWorkbenchForTest(t, project, testWorkspaceID)
	issue := dbfx.Issue(t, "Pending questions", testutil.Cols{"project_id": project})
	agent := dbfx.Agent(t, "Lead", dbfx.Runtime(t, "Test daemon"))
	ask := func(parent any) string {
		return dbfx.Comment(t, issue, "[@Owner](mention://member/"+testUserID+") Which option?", testutil.Cols{"author_type": "agent", "author_id": agent, "parent_id": parent})
	}
	check := func(want any) {
		t.Helper()
		if got := readWorkbenchCard(t, h, issue)["question_id"]; got != want {
			t.Errorf("pending question = %v, want %v", got, want)
		}
	}
	other := ask(nil)
	root := ask(nil)
	answer := dbfx.Comment(t, issue, "First answer", testutil.Cols{"parent_id": root})
	follow := ask(answer)
	check(follow)
	dbfx.Comment(t, issue, "Follow-up answer", testutil.Cols{"parent_id": root})
	check(other)
	dbfx.Comment(t, issue, "Another answer", testutil.Cols{"parent_id": other})
	check(nil)
	next := ask(follow)
	check(next)
	dbfx.Comment(t, issue, "Removed", testutil.Cols{"parent_id": next, "deleted_at": testutil.Raw("now()")})
	check(next)
	dbfx.Comment(t, issue, "Direct nested answer", testutil.Cols{"parent_id": next})
	check(nil)
}
