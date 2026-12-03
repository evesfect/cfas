package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/evesfect/cfas/hub/internal/api"
)

func call(t *testing.T, method, url string, body any, out any) int {
	t.Helper()
	var r io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		r = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, url, r)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func TestSettingsAPI(t *testing.T) {
	t.Parallel()
	url, _ := startHub(t)
	for _, tc := range []struct {
		rule string
		body api.SettingsUpdate
		want int
	}{
		{"the owner must be human", api.SettingsUpdate{Owner: ptr("claude:1")}, http.StatusBadRequest},
		{"setting the owner", api.SettingsUpdate{Owner: ptr("human:eve")}, http.StatusOK},
	} {
		if got := call(t, "PATCH", url+"/settings", tc.body, nil); got != tc.want {
			t.Errorf("%s: status %d, want %d", tc.rule, got, tc.want)
		}
	}
	var settings api.Settings
	call(t, "GET", url+"/settings", nil, &settings)
	if settings.Owner != "human:eve" {
		t.Errorf("settings after the update = %+v", settings)
	}
}
