package monitor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type event struct {
	Seq       int64           `json:"seq"`
	TS        time.Time       `json:"ts"`
	Type      string          `json:"type"`
	Project   string          `json:"project"`
	Task      string          `json:"task"`
	Attention bool            `json:"attention"`
	Data      json.RawMessage `json:"data"`
}

type update struct {
	event     event
	connected bool
}

func readEvents(r io.Reader, since int64, emit func(event)) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 8<<20)
	var data strings.Builder
	for scanner.Scan() {
		line := scanner.Text()
		if text, ok := strings.CutPrefix(line, "data:"); ok {
			if data.Len()+len(text) > 8<<20 {
				return errors.New("event data exceeds 8 MiB")
			}
			data.WriteString(strings.TrimPrefix(text, " "))
			data.WriteByte('\n')
			continue
		}
		if line != "" || data.Len() == 0 {
			continue
		}
		var ev event
		if err := json.Unmarshal([]byte(data.String()), &ev); err != nil {
			return fmt.Errorf("decode event: %w", err)
		}
		data.Reset()
		if ev.Seq <= since {
			continue
		}
		since = ev.Seq
		emit(ev)
	}
	return scanner.Err()
}

func follow(ctx context.Context, client *http.Client, base string, out chan<- update) {
	var since int64
	delay := 100 * time.Millisecond
	send := func(u update) {
		select {
		case out <- u:
		case <-ctx.Done():
		}
	}
	for ctx.Err() == nil {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/events?since="+strconv.FormatInt(since, 10), nil)
		if err != nil {
			send(update{})
			return
		}
		req.Header.Set("Accept", "text/event-stream")
		resp, err := client.Do(req)
		if err == nil {
			mimeType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
			if resp.StatusCode == http.StatusOK && mimeType == "text/event-stream" {
				send(update{connected: true})
				_ = readEvents(resp.Body, since, func(ev event) {
					since = ev.Seq
					delay = 100 * time.Millisecond
					send(update{event: ev, connected: true})
				})
			}
			resp.Body.Close()
		}
		if ctx.Err() != nil {
			return
		}
		send(update{})
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(2*delay, 5*time.Second)
	}
}
