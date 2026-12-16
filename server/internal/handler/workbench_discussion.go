package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	discussionKey    = "workbench.collaboration"
	productKey       = "workbench.product"
	deliveryKey      = "workbench.delivery"
	discussionOrigin = "workbench"
	maxProductRounds = 3
)

// The issue stores only the current agreement and pointers into its native
// comment thread. Long replies, the owner's decision and deliveries stay in
// comments. Project IDs identify the parties, never external project names.
type workbenchDiscussion struct {
	Version      int64                       `json:"version"`
	Thread       pgtype.UUID                 `json:"thread"`
	Last         pgtype.UUID                 `json:"last"`
	Phase        string                      `json:"phase"`
	Lead         string                      `json:"lead"`
	Turn         string                      `json:"turn,omitempty"`
	Members      map[string]discussionMember `json:"members"`
	Consensus    string                      `json:"consensus,omitempty"`
	Dependencies string                      `json:"dependencies,omitempty"`
	Acceptance   string                      `json:"acceptance,omitempty"`
	Dispute      string                      `json:"dispute,omitempty"`
	Decision     pgtype.UUID                 `json:"decision"`
	Report       pgtype.UUID                 `json:"report"`
}

type discussionMember struct {
	Agent    string `json:"agent_id"`
	Rounds   int    `json:"rounds"`
	Position string `json:"position,omitempty"`
	Work     string `json:"work,omitempty"`
}

type discussionProduct struct {
	Name    string `json:"name"`
	Agent   string `json:"agent_id"`
	Manager string `json:"manager"`
}

type collaborationRequest struct {
	ID           string            `json:"id"`
	Revision     int64             `json:"revision"`
	Version      int64             `json:"version"`
	Action       string            `json:"action"`
	Project      string            `json:"project_id"`
	Message      string            `json:"message"`
	Position     string            `json:"position"`
	Consensus    string            `json:"consensus"`
	Dependencies string            `json:"dependencies"`
	Acceptance   string            `json:"acceptance"`
	Dispute      string            `json:"dispute"`
	Work         map[string]string `json:"work"`
}

func discussionOf(root db.Issue) (workbenchDiscussion, bool) {
	var d workbenchDiscussion
	raw, _ := parseIssueMetadata(root.Metadata)[discussionKey].(string)
	if json.Unmarshal([]byte(raw), &d) != nil || !d.Thread.Valid || d.Lead != uuidToString(root.ProjectID) {
		return workbenchDiscussion{}, false
	}
	return d, true
}

func (d workbenchDiscussion) executing() bool { return d.Phase == "working" || d.Phase == "reported" }

func (d workbenchDiscussion) accepts(team map[string]discussionProduct) bool {
	for project, member := range d.Members {
		if member.Agent == "" || team[project].Agent != member.Agent {
			return false
		}
	}
	return true
}

func (in *collaborationRequest) clean() bool {
	for _, field := range []*string{&in.Message, &in.Consensus, &in.Dependencies, &in.Acceptance, &in.Dispute} {
		*field = strings.TrimSpace(*field)
		if !validDiscussionText(*field) || len(*field) > 16000 {
			return false
		}
	}
	for key, work := range in.Work {
		work = strings.TrimSpace(work)
		if work == "" || !validDiscussionText(work) || utf8.RuneCountInString(work) > 150 || strings.ContainsAny(work, "\n\r") {
			return false
		}
		in.Work[key] = work
	}
	return in.Version > 0 && in.Revision > 0 && in.ID != ""
}

func validDiscussionText(s string) bool {
	return !strings.ContainsRune(s, 0) && !strings.Contains(strings.ToLower(s), "mention://")
}

// Exactly one open turn prevents fan-out and mutual mentions from forming a
// loop. Only an explicit response can return control to the lead. Neither a
// regular comment nor a run finishing advances the discussion.
func (d *workbenchDiscussion) advance(in collaborationRequest, project string, team map[string]discussionProduct, id pgtype.UUID) (string, error) {
	if !d.Thread.Valid {
		if in.Action != "ask" || project != d.Lead {
			return "", errors.New("the lead must start by asking another product manager")
		}
		d.Thread, d.Phase, d.Turn = id, "discussion", d.Lead
		d.Members = map[string]discussionMember{d.Lead: {Agent: team[d.Lead].Agent}}
	}
	d.Last = id
	switch in.Action {
	case "ask":
		target, ok := team[in.Project]
		if d.Phase != "discussion" || project != d.Lead || d.Turn != project || !ok || in.Project == project || in.Message == "" {
			return "", errors.New("ask one available product on the lead's turn")
		}
		member := d.Members[in.Project]
		if member.Rounds >= maxProductRounds {
			return "", errors.New("discussion limit reached for this product; summarize the decisions and any outstanding dispute")
		}
		member.Agent, member.Position = target.Agent, ""
		member.Rounds++
		d.Members[in.Project] = member
		d.Turn = in.Project
	case "reply":
		if d.Phase != "discussion" || project == d.Lead || project != d.Turn || in.Message == "" ||
			(in.Position != "agree" && in.Position != "question" && in.Position != "disagree") {
			return "", errors.New("the addressed manager must reply with agree, question or disagree")
		}
		member := d.Members[project]
		member.Position = in.Position
		d.Members[project] = member
		d.Turn = d.Lead
	case "plan":
		if project != d.Lead || d.Turn != d.Lead || (d.Phase != "discussion" && d.Phase != "decided") {
			return "", errors.New("collect every response before publishing the plan")
		}
		return d.plan(in, team)
	case "decide":
		if project != "" || d.Phase != "decision" || in.Message == "" {
			return "", errors.New("the owner must decide the open question")
		}
		d.Phase, d.Decision, d.Turn = "decided", id, d.Lead
	case "report":
		if project != d.Lead || !d.executing() || in.Message == "" {
			return "", errors.New("the lead must consolidate the completed product results")
		}
		d.Phase, d.Report = "reported", id
	default:
		return "", errors.New("unsupported discussion action")
	}
	return in.Message, nil
}

func (d *workbenchDiscussion) plan(in collaborationRequest, team map[string]discussionProduct) (string, error) {
	if in.Consensus == "" || in.Dependencies == "" || in.Acceptance == "" || len(in.Work) != len(d.Members) {
		return "", errors.New("include consensus, dependencies, acceptance and one assignment per product including the lead")
	}
	if d.Decision.Valid && in.Dispute != "" {
		return "", errors.New("incorporate the owner's decision in the final plan")
	}
	lines := []string{in.Consensus}
	for _, project := range slices.Sorted(maps.Keys(d.Members)) {
		member := d.Members[project]
		if in.Work[project] == "" {
			return "", errors.New("missing work for a participating product")
		}
		if project != d.Lead && member.Position != "agree" && !d.Decision.Valid && in.Dispute == "" {
			return "", errors.New("answer the outstanding question or present the remaining disagreement for decision")
		}
		member.Work = in.Work[project]
		d.Members[project] = member
		lines = append(lines, fmt.Sprintf("- %s · %s", team[project].Name, member.Work))
	}
	d.Consensus, d.Dependencies, d.Acceptance = in.Consensus, in.Dependencies, in.Acceptance
	d.Turn, d.Phase = "", "working"
	lines = append(lines, in.Dependencies, in.Acceptance)
	if in.Dispute != "" {
		d.Phase, d.Dispute = "decision", in.Dispute
		lines = append(lines, in.Dispute)
	}
	return strings.Join(lines, "\n\n"), nil
}
