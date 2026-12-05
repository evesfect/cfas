package main

import (
	"context"
	"testing"

	"github.com/evesfect/cfas/cfas/internal/validator"
)

func TestMonitorControlsUseCallerIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		env    map[string]string
		caller string
	}{
		{"explicit human", map[string]string{"CFAS_ID": "human:operator"}, "human:operator"},
		{"explicit shell agent", map[string]string{"CFAS_ID": "agent:7"}, ""},
		{"unregistered agent session", map[string]string{"CODEX_THREAD_ID": "unknown"}, ""},
		{"agent session with inherited human", map[string]string{"CLAUDE_CODE_SESSION_ID": "session", "CFAS_ID": "human:operator"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			url, requests := fakeControl(t)
			v, err := validator.NewClientWithResponses(url)
			if err != nil {
				t.Fatal(err)
			}
			c := cli{ctx: context.Background(), validator: v, getenv: func(key string) string { return tc.env[key] }}
			control := c.monitorControl()
			if tc.caller == "" {
				if control != nil {
					t.Fatal("agent session was offered engine controls")
				}
				return
			}
			if control == nil {
				t.Fatal("human was denied engine controls")
			}
			if _, err := control("run"); err != nil {
				t.Fatal(err)
			}
			if len(*requests) != 1 || (*requests)[0] != "run as "+tc.caller {
				t.Fatalf("requests %v", *requests)
			}
		})
	}
}
