package wire

import (
	"errors"
	"strings"
	"testing"
)

func TestReadMembersByDecodedName(t *testing.T) {
	m, err := ReadMembers([]byte(`{"From_turn":"x","\u006eame":"n","other":1}`), true, "from_turn", "name")
	if err != nil {
		t.Fatal(err)
	}
	if m["from_turn"].Present {
		t.Error("From_turn read as from_turn")
	}
	if got := string(m["name"].Raw); !m["name"].Present || got != `"n"` {
		t.Errorf("escaped name: %+v", m["name"])
	}
}

func TestReadMembersRepeated(t *testing.T) {
	for _, body := range []string{
		`{"name":"a","\u006eame":"b"}`,
		`{"name":"a","name":"a"}`,
		`{"submission_id":"A","\u0073ubmission_id":"B","close":true}`,
		`{"close":true,"close":true}`,
		`{"name":null,"name":"a"}`,
	} {
		_, err := ReadMembers([]byte(body), true, "name", "submission_id", "close")
		if !errors.Is(err, ErrMemberRepeated) {
			t.Errorf("%s: err = %v", body, err)
		}
	}
}

func TestReadMembersIgnoresUnknown(t *testing.T) {
	m, err := ReadMembers([]byte(`{"x":1,"\u0078":2,"Name":"c","name":"a"}`), false, "name")
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 1 || string(m["name"].Raw) != `"a"` {
		t.Errorf("got %+v", m)
	}
}

func TestReadMembersNull(t *testing.T) {
	body := []byte(`{"name":null}`)
	m, _ := ReadMembers(body, true, "name")
	if m["name"].Present {
		t.Error("null should be absent")
	}
	m, _ = ReadMembers(body, false, "name")
	if !m["name"].Present || string(m["name"].Raw) != "null" {
		t.Errorf("null should be present: %+v", m["name"])
	}
}

func TestReadMembersNotObject(t *testing.T) {
	for _, body := range []string{``, `[]`, `"x"`, `{"a":1`, `{"a":1} x`, `{a:1}`, `{"a" 1}`,
		`{"name":tru}`, `{"name":01}`, `{"name":{"x":1]}`, `{"name":"ok","bad":"\x"}`, `{"a":[1,,]}`, "{\"a\":\"\xff\"}"} {
		if _, err := ReadMembers([]byte(body), false, "a"); err == nil {
			t.Errorf("%q accepted", body)
		}
	}
	if _, err := ReadMembers([]byte(` { } `), false, "a"); err != nil {
		t.Errorf("empty object: %v", err)
	}
}

func TestWellFormedString(t *testing.T) {
	ok := map[string]string{
		`"line\nbreak"`:  "line\nbreak",
		`"\ud83d\ude00"`: "\U0001F600",
		`"  x  "`:        "  x  ",
		`""`:             "",
		`"\u006eame"`:    "name",
	}
	for raw, want := range ok {
		got, err := WellFormedString([]byte(raw))
		if err != nil || got != want {
			t.Errorf("%s: %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{`"\ud800"`, `"\udc00"`, `"\ud800x"`, "\"\xff\"", `1`, `null`, `"a`, `"a" "b"`} {
		if _, err := WellFormedString([]byte(raw)); !errors.Is(err, ErrMalformedString) {
			t.Errorf("%q: %v", raw, err)
		}
	}
}

func TestLengthBounds(t *testing.T) {
	// 128 bytes as decoded, every character escaped on the wire.
	raw := `"` + strings.Repeat(`\u0061`, 128) + `"`
	id, err := WellFormedString([]byte(raw))
	if err != nil || len(raw) <= 128 || !RequestIDWithinBound(id) {
		t.Fatalf("escaped 128-byte id: %v", err)
	}
	if RequestIDWithinBound(id + "a") {
		t.Error("129 accepted")
	}
	if !CreationIDWithinBound(strings.Repeat("a", 128)) || CreationIDWithinBound(strings.Repeat("a", 129)) {
		t.Error("creation_id bound")
	}
	if !SubmissionIDWithinBound(strings.Repeat("a", 256)) || SubmissionIDWithinBound(strings.Repeat("a", 257)) {
		t.Error("submission_id bound")
	}
	// bytes, not characters
	if RequestIDWithinBound(strings.Repeat("é", 65)) {
		t.Error("130 bytes accepted")
	}
}

func TestFormDetail(t *testing.T) {
	if FormDetail(true, DetailSubmissionIDTooLong) != DetailRequestIDTooLong {
		t.Error("request id should win")
	}
	if FormDetail(false, DetailSubmissionIDTooLong) != DetailSubmissionIDTooLong {
		t.Error("other detail")
	}
}

func TestCloseIsTrue(t *testing.T) {
	if CloseIsTrue([]byte("true")) != nil {
		t.Error("true rejected")
	}
	for _, raw := range []string{"false", `"true"`, "1", "null"} {
		if CloseIsTrue([]byte(raw)) == nil {
			t.Errorf("%s accepted", raw)
		}
	}
}
