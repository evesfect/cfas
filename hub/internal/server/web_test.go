package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestServesHubWebBesideTheAPI(t *testing.T) {
	t.Parallel()
	url, _ := startHub(t)
	for _, tc := range []struct {
		path, contentType string
		status            int
	}{
		{"/", "text/html", http.StatusOK},
		{"/settings", "application/json", http.StatusOK},
		{"/missing.js", "", http.StatusNotFound},
	} {
		resp, err := http.Get(url + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.status || !strings.HasPrefix(resp.Header.Get("Content-Type"), tc.contentType) {
			t.Errorf("%s: %d %q, want %d %q", tc.path, resp.StatusCode, resp.Header.Get("Content-Type"), tc.status, tc.contentType)
		}
	}
}
