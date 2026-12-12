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
		path := "repos/" + slug + "/commits?sha=main&per_page=100"
		if page > 1 {
			path = fmt.Sprintf("repos/%s/commits?sha=%s&per_page=100&page=%d", slug, h.Tip, page)
		}
		args := []string{"api", path, "--include"}
		if page == 1 && prev.ETag != "" {
			args = append(args, "-H", "If-None-Match: "+prev.ETag)
		}
		data, err := run(ctx, "gh", args...)
		r := textproto.NewReader(bufio.NewReader(bytes.NewReader(data)))
		line, _ := r.ReadLine()
		code := strings.Fields(line)
		if len(code) < 2 || !strings.HasPrefix(code[0], "HTTP/") {
			return History{}, reset, errUnavailable
		}
		headers, headerErr := r.ReadMIMEHeader()
		reset = retryAt(headers, now, code[1])
		if code[1] == "304" && page == 1 && prev.ETag != "" {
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
		if err != nil || headerErr != nil || code[1] != "200" {
			return History{}, reset, errUnavailable
		}
		var rows []struct {
			SHA    string
			Commit struct {
				Message   string
				Committer struct{ Date time.Time }
			}
		}
		if json.NewDecoder(r.R).Decode(&rows) != nil || rows == nil {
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
