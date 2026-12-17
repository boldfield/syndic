package wire

import (
	"encoding/json"
	"testing"
)

func TestReloadEncodings(t *testing.T) {
	cases := []struct {
		name string
		v    any
		want string
	}{
		{"request", ReloadRequest{}, `{}`},
		{"request force", ReloadRequest{Force: true}, `{"force":true}`},
		{"accepted", ReloadAcceptedReply{RunID: "r", ReloadID: "x", RosterFileSHA256: "h"}, `{"run_id":"r","reload_id":"x","roster_file_sha256":"h"}`},
		{"stopping without reload", EvEngineStopping{RunID: "r"}, `{"run_id":"r"}`},
		{"stopping with reload", EvEngineStopping{RunID: "r", ReloadID: "x"}, `{"run_id":"r","reload_id":"x"}`},
		{"roster_invalid", Error{Code: ErrorCodeRosterInvalid, Refusals: []string{"a", "b"}}, `{"code":"roster_invalid","refusals":["a","b"]}`},
	}
	for _, tc := range cases {
		b, err := json.Marshal(tc.v)
		if err != nil || string(b) != tc.want {
			t.Errorf("%s: %s %v, want %s", tc.name, b, err, tc.want)
		}
	}
	for name, v := range map[string]any{"hello": HelloReply{}, "started": EvEngineStarted{}} {
		b, _ := json.Marshal(v)
		var m map[string]json.RawMessage
		_ = json.Unmarshal(b, &m)
		if _, ok := m["reload_id"]; ok {
			t.Errorf("%s: reload_id present when absent: %s", name, b)
		}
	}
	zero, _ := json.Marshal(HelloReply{})
	var zm map[string]json.RawMessage
	_ = json.Unmarshal(zero, &zm)
	if _, ok := zm["roster_file_sha256"]; !ok {
		t.Errorf("hello: roster_file_sha256 absent from zero value: %s", zero)
	}
	b, _ := json.Marshal(HelloReply{ReloadID: "x", RosterFileSHA256: "h"})
	var m map[string]string
	_ = json.Unmarshal(b, &m)
	if m["reload_id"] != "x" || m["roster_file_sha256"] != "h" {
		t.Errorf("hello = %s", b)
	}
	if ReloadDetailNoExecutable != "no_executable" || ReloadDetailCheckNotStarted != "check_not_started" ||
		ReloadDetailCheckTimeout != "check_timeout" || ReloadDetailCheckOutput != "check_output" ||
		ReloadDetailCheckError != "check_error" || ReloadDetailExecutableChanged != "executable_changed" ||
		BusyDetailReload != "reload" || BusyDetailApply != "apply" || BusyDetailDelivery != "delivery" {
		t.Error("detail word changed")
	}
}
