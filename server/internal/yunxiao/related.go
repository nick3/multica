package yunxiao

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// A reference is source material, never a second assignment. Expose no
// target ID, owner, comments, activity payloads or further relations.
type relatedContext struct {
	Code        string `json:"code"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	Updated     int64  `json:"updated"`
	Status      string `json:"status"`
	Description string `json:"description"`
	Truncated   bool   `json:"truncated"`
}

type relatedPage struct {
	Source    string          `json:"source"`
	Version   int64           `json:"version"`
	Page      int             `json:"page"`
	HasMore   bool            `json:"has_more"`
	Reference *relatedContext `json:"reference"`
}

type relationEvent struct {
	ResourceID, EventType, ActionType string
	EventTime                         int64
	Property                          struct{ PropertyID string }
	RelatedResource                   struct{ ResourceID, ResourceType string }
}

// The connector exposes history, not a live relation list. Both ends must
// report a current association. A removal wins timestamp ties in either order.
func (c *Client) associations(source string) (map[string]relationEvent, error) {
	params := map[string]any{"organizationId": c.Scope.Organization, "workItemId": source}
	var events []relationEvent
	if err := c.connection.read("list_workitem_activities", params, &events); err != nil {
		return nil, err
	}
	if events == nil {
		return nil, errors.New("missing work item history")
	}
	latest := make(map[string]relationEvent)
	for _, ev := range events {
		if ev.EventType != "workitem.association.changed" || ev.Property.PropertyID != "ASSOCIATED" || ev.RelatedResource.ResourceType != "Workitem" {
			continue
		}
		other := ev.RelatedResource.ResourceID
		if ev.ResourceID != source || ev.EventTime <= 0 || !itemID.MatchString(other) || other == source {
			return nil, errors.New("invalid work item association")
		}
		previous := latest[other]
		if ev.EventTime > previous.EventTime || (ev.EventTime == previous.EventTime && ev.ActionType != "associate") {
			latest[other] = ev
		}
	}
	for id, ev := range latest {
		if ev.ActionType != "associate" {
			delete(latest, id)
		}
	}
	return latest, nil
}

func (c *Client) related(in arguments) (relatedPage, error) {
	source, err := c.readAssignment(in)
	if err != nil {
		return relatedPage{}, err
	}
	if source.GmtModified != in.Updated || source.brief().Closed {
		return relatedPage{}, errors.New("refresh the open assignment and its version")
	}
	links, err := c.associations(source.ID)
	if err != nil {
		return relatedPage{}, err
	}
	page := relatedPage{Source: source.SerialNumber, Version: in.Updated, Page: in.Page, HasMore: in.Page < len(links)}
	if len(links) == 0 && in.Page == 1 {
		return page, nil
	}
	if in.Page > len(links) {
		return relatedPage{}, errors.New("refresh the first page of related work")
	}
	id := slices.Sorted(maps.Keys(links))[in.Page-1]
	reverse, err := c.associations(id)
	if err != nil {
		return relatedPage{}, err
	}
	if _, ok := reverse[source.ID]; !ok {
		return relatedPage{}, errors.New("unable to verify both sides of the association")
	}
	var item assignment
	params := map[string]any{"organizationId": c.Scope.Organization, "workItemId": id}
	if err := c.connection.read("get_work_item", params, &item); err != nil {
		return relatedPage{}, err
	}
	if item.ID != id || item.LogicalStatus != "NORMAL" || !c.Scope.allowsSpace(item.Space.ID) || !itemID.MatchString(item.SerialNumber) || item.GmtModified <= 0 || item.Status.Name == "" {
		return relatedPage{}, errors.New("invalid or unavailable related work item")
	}
	brief := item.brief()
	description, cut := clip(referenceText(item.Description), 4000)
	page.Reference = &relatedContext{Code: brief.Code, URL: brief.URL, Title: brief.Title, Updated: brief.Updated, Status: brief.Status, Description: description, Truncated: cut || brief.TitleTruncated}
	return page, nil
}

// Rich text contains two copies of the document. Only keep visible text,
// without attributes, attachment URLs or the editor's metadata.
func referenceText(raw string) string {
	var rich struct{ HTMLValue *string }
	if json.Unmarshal([]byte(raw), &rich) != nil || rich.HTMLValue == nil {
		return raw
	}
	z := html.NewTokenizer(strings.NewReader(*rich.HTMLValue))
	var parts []string
	for {
		switch z.Next() {
		case html.ErrorToken:
			return strings.Join(parts, " ")
		case html.TextToken:
			if part := strings.TrimSpace(string(z.Text())); part != "" {
				parts = append(parts, part)
			}
		case html.StartTagToken:
			tag, _ := z.TagName()
			if string(tag) == "script" || string(tag) == "style" {
				z.Next()
			}
		}
	}
}
