package yunxiao

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// WriteRequest is constructed by the server from a verified native issue.
// Only the server may resolve the organization's PAT and source IDs.
type WriteRequest struct {
	Space, Item       string
	Version           int64
	Kind, Text, Figma string
	Image             []byte
}

type workflowStatus struct{ ID, Name, NameEn, DisplayName string }

func targetStatus(list []workflowStatus, text string, automatic bool) (string, error) {
	var id string
	for _, s := range list {
		match := s.Name == text || s.DisplayName == text
		if automatic {
			match = false
			for _, name := range []string{s.Name, s.NameEn, s.DisplayName} {
				switch strings.ToLower(strings.TrimSpace(name)) {
				case "处理中", "进行中", "正在处理", "in progress", "in_progress", "processing":
					match = true
				}
			}
		}
		if match {
			if !itemID.MatchString(s.ID) || id != "" && id != s.ID {
				return "", errors.New("ambiguous workflow status")
			}
			id = s.ID
		}
	}
	if id == "" {
		return "", errors.New("no matching workflow status")
	}
	return id, nil
}

func (d *directReader) write(method, path string, data any, dest any) error {
	var buf bytes.Buffer
	typ := "application/json"
	if image, ok := data.([]byte); ok {
		ext := "png"
		switch http.DetectContentType(image) {
		case "image/jpeg":
			ext = "jpg"
		case "image/png":
		default:
			return errors.New("invalid screenshot")
		}
		w := multipart.NewWriter(&buf)
		part, err := w.CreateFormFile("file", "design."+ext)
		if err != nil {
			return err
		}
		if _, err = part.Write(image); err != nil {
			return err
		}
		if err = w.Close(); err != nil {
			return err
		}
		typ = w.FormDataContentType()
	} else if err := json.NewEncoder(&buf).Encode(data); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(d.ctx, method, apiRoot+path, &buf)
	if err != nil {
		return errors.New("invalid request")
	}
	req.Header.Set("x-yunxiao-token", d.token)
	req.Header.Set("Content-Type", typ)
	req.Header.Set("Accept", "application/json")
	client := http.Client{Timeout: 25 * time.Second, Transport: d.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("write outcome unknown")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("Yunxiao HTTP %d", res.StatusCode)
	}
	if dest != nil && json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(dest) != nil {
		return errors.New("unconfirmed response")
	}
	return nil
}

// Write always re-reads the assignee, project, version and workflow. Never
// promote an item already in testing/review, follow a redirect or retry POST.
func (c *Client) Write(in WriteRequest) (int64, error) {
	if c.direct == nil || !itemID.MatchString(in.Space) || !itemID.MatchString(in.Item) || in.Version <= 0 || !itemID.MatchString(c.Scope.Organization) {
		return 0, errors.New("invalid source")
	}
	if err := c.verifyAccount(); err != nil {
		return 0, err
	}
	args := arguments{Space: in.Space, Item: in.Item}
	item, err := c.readAssignment(args)
	if err != nil {
		return 0, err
	}
	if item.GmtModified != in.Version || item.brief().Closed {
		return 0, errors.New("source changed or closed")
	}
	base := "/projex/organizations/" + c.Scope.Organization + "/workitems/" + in.Item
	var status string
	switch in.Kind {
	case "start", "status":
		var wf struct {
			DefaultStatusID string
			Statuses        []workflowStatus
		}
		if _, err := c.direct.request(base+"/workflow", nil, &wf); err != nil {
			return 0, err
		}
		status, err = targetStatus(wf.Statuses, in.Text, in.Kind == "start")
		if err != nil {
			return 0, err
		}
		if status == item.Status.ID {
			return item.GmtModified, nil
		}
		if in.Kind == "start" && (item.Status.ID == "" || item.Status.ID != wf.DefaultStatusID || item.StatusStageID != "1") {
			return 0, errors.New("already beyond initial status")
		}
		err = c.direct.write("PUT", base, map[string]string{"status": status}, nil)
	case "description":
		err = c.direct.write("PUT", base, map[string]string{"description": in.Text, "formatType": "MARKDOWN"}, nil)
	case "comment", "delivery":
		text := in.Text
		if in.Figma != "" {
			text += "\n\n[Figma](" + in.Figma + ")"
		}
		if len(in.Image) > 0 {
			var file struct{ ID, EmbedURL string }
			if err := c.direct.write("POST", base+"/attachments", in.Image, &file); err != nil {
				return 0, err
			}
			u, e := url.Parse(file.EmbedURL)
			if file.ID == "" || e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.ContainsAny(file.EmbedURL, "\r\n() <>") {
				return 0, errors.New("check uploaded screenshot")
			}
			text += "\n\n![Design](" + file.EmbedURL + ")"
		}
		var comment struct{ ID string }
		err = c.direct.write("POST", base+"/comments", map[string]string{"content": text, "formatType": "MARKDOWN"}, &comment)
		if err == nil && comment.ID == "" {
			err = errors.New("check posted comment")
		}
	default:
		return 0, errors.New("invalid action")
	}
	if err != nil {
		return 0, err
	}
	after, err := c.readAssignment(args)
	if err != nil || after.GmtModified < item.GmtModified || status != "" && after.Status.ID != status {
		return 0, errors.New("verify write on Yunxiao")
	}
	// A concurrent description/title change must still appear in the intake.
	if in.Kind == "description" || after.Subject != item.Subject || after.Description != item.Description {
		return 0, nil
	}
	return after.GmtModified, nil
}
