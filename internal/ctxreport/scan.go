package ctxreport

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// scan reads a snapshot one complete line at a time. The trailing partial
// line, if any, belongs to the next invocation. Claude can write individual
// lines far longer than bufio.Scanner's default limit.
func (idx *index) scan(r io.ReaderAt, size int64) error {
	reader := bufio.NewReaderSize(io.NewSectionReader(r, idx.Offset, size-idx.Offset), 128<<10)
	for idx.Offset < size {
		line, err := reader.ReadBytes('\n')
		if err == io.EOF {
			if idx.Offset+int64(len(line)) != size {
				return io.ErrUnexpectedEOF
			}
			break
		}
		if err != nil {
			return err
		}
		if err := idx.record(line); err != nil {
			return fmt.Errorf("at byte %d: %w", idx.Offset, err)
		}
		idx.Offset += int64(len(line))
	}
	return nil
}

func (idx *index) record(line []byte) error {
	var record struct {
		Type      string `json:"type"`
		Subtype   string `json:"subtype"`
		Timestamp string `json:"timestamp"`
		Message   struct {
			ID    string `json:"id"`
			Model string `json:"model"`
			Usage *struct {
				Input    int64 `json:"input_tokens"`
				Creation int64 `json:"cache_creation_input_tokens"`
				Read     int64 `json:"cache_read_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
	}
	if len(bytes.TrimSpace(line)) == 0 {
		return nil
	}
	if err := json.Unmarshal(line, &record); err != nil {
		return fmt.Errorf("invalid transcript record")
	}
	msg := record.Message
	boundary := record.Type == "system" && record.Subtype == "compact_boundary"
	if !boundary && (record.Type != "assistant" || msg.Model == "<synthetic>" || msg.Usage == nil) {
		return nil
	}
	at, err := time.Parse(time.RFC3339Nano, record.Timestamp)
	if err != nil {
		return fmt.Errorf("invalid transcript timestamp")
	}
	e := event{At: at.UTC(), Offset: idx.Offset, Boundary: boundary}
	if boundary {
		idx.Boundaries = append(idx.Boundaries, e)
		return nil
	}
	if msg.ID == "" {
		return fmt.Errorf("missing message ID on assistant usage")
	}
	u := msg.Usage
	e.Tokens = u.Input + u.Creation + u.Read
	// Replace both timestamp and usage even if earlier chunks came from
	// the index. Filtering first would misplace calls spanning a window.
	idx.Calls[digest([]byte(msg.ID))] = e
	return nil
}
