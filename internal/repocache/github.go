package repocache

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/progress"
)

// The first URL never contains the sliding report window. Its ETag therefore
// remains usable across reports. Pin subsequent pages to that page's SHA, and
// publish nothing until the whole window has been read.
func remoteHistory(ctx context.Context, run Runner, slug string, prev History, now, since time.Time) (History, time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, ReadBudget)
	defer cancel()
	h := History{Since: since}
	var reset time.Time
	for page := 1; ; page++ {
		if now.Before(reset) {
			return History{}, reset, errUnavailable
		}
		path := "repos/" + slug + "/commits?sha=main&per_page=100"
		if page > 1 {
			path = fmt.Sprintf("repos/%s/commits?sha=%s&per_page=100&page=%d", slug, h.Tip, page)
		}
		tag := ""
		if page == 1 {
			tag = prev.ETag
		}
		status, headers, body, err := api(ctx, run, path, tag)
		reset = retryAt(headers, now, status)
		if status == "304" && page == 1 && prev.ETag != "" {
			if !since.Before(prev.Since) {
				return prev, reset, nil
			}
			h = prev
			h.Since = since
			if len(h.Commits) < 100 || h.Commits[len(h.Commits)-1].When.Before(since) {
				return h, reset, nil
			}
			h.Commits = h.Commits[:100:100]
			continue
		}
		if err != nil || status != "200" {
			return History{}, reset, errUnavailable
		}
		var rows []struct {
			SHA    string
			Commit struct {
				Message   string
				Committer struct{ Date time.Time }
			}
		}
		if body.Decode(&rows) != nil || rows == nil {
			return History{}, reset, errUnavailable
		}
		if page == 1 {
			h.ETag = headers.Get("ETag")
			if len(rows) > 0 {
				h.Tip = rows[0].SHA
				if h.Tip != "" && h.Tip == prev.Tip && !since.Before(prev.Since) {
					prev.ETag = h.ETag
					return prev, reset, nil
				}
			}
		}
		for _, row := range rows {
			if row.Commit.Committer.Date.IsZero() {
				return History{}, reset, errUnavailable
			}
			subject, _, _ := strings.Cut(row.Commit.Message, "\n")
			h.Commits = append(h.Commits, progress.Commit{When: row.Commit.Committer.Date, Subject: subject})
		}
		if !strings.Contains(headers.Get("Link"), `rel="next"`) {
			h.Since = time.Time{} // The whole history is present.
			return h, reset, nil
		}
		if len(rows) == 0 || !objectID.MatchString(h.Tip) {
			return History{}, reset, errUnavailable
		}
		if rows[len(rows)-1].Commit.Committer.Date.Before(since) {
			h.Since = rows[len(rows)-1].Commit.Committer.Date
			return h, reset, nil
		}
	}
}

// api reads gh's status and headers even on a nonzero exit (including
// HTTP 304). Never pass a command error or a header to a report or log.
func api(ctx context.Context, run Runner, path, etag string) (string, textproto.MIMEHeader, *json.Decoder, error) {
	args := []string{"api", path, "--include"}
	if etag != "" {
		args = append(args, "-H", "If-None-Match: "+etag)
	}
	data, err := run(ctx, "gh", args...)
	r := textproto.NewReader(bufio.NewReader(bytes.NewReader(data)))
	line, _ := r.ReadLine()
	code := strings.Fields(line)
	if len(code) < 2 || !strings.HasPrefix(code[0], "HTTP/") {
		return "", nil, nil, errUnavailable
	}
	headers, headerErr := r.ReadMIMEHeader()
	if err != nil || headerErr != nil {
		return code[1], headers, nil, errUnavailable
	}
	return code[1], headers, json.NewDecoder(r.R), nil
}

// retryAt keeps only the deadline. Command errors, response bodies and
// headers may contain private data and never enter a report or a log.
func retryAt(h textproto.MIMEHeader, now time.Time, status string) time.Time {
	var until time.Time
	if h.Get("X-RateLimit-Remaining") == "0" || status == "403" || status == "429" {
		if sec, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			until = time.Unix(sec, 0)
		}
	}
	if v := h.Get("Retry-After"); v != "" {
		at, err := http.ParseTime(v)
		if sec, e := strconv.ParseUint(v, 10, 32); e == nil {
			at = now.Add(time.Duration(sec) * time.Second)
		} else if err != nil {
			return until
		}
		if at.After(until) {
			until = at
		}
	}
	return until
}
