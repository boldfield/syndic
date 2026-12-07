package wire

import (
	"strings"
	"testing"
)

func TestFindMember(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		count int
		value string
	}{
		{"absent", `{"id":"x"}`, 0, ""},
		{"empty object", `{}`, 0, ""},
		{"one", `{"id":"x","name":"a b"}`, 1, `"a b"`},
		{"two", `{"name":"a","x":[1,{"name":2}],"name":"b"}`, 2, `"a"`},
		{"case differs", `{"Name":"a"}`, 0, ""},
		{"name and Name", `{"Name":"a", "name" : "b" }`, 1, `"b"`},
		{"escaped key", `{"\u006eame":"a"}`, 1, `"a"`},
		{"escaped and plain", `{"\u006eame":"a","name":"b"}`, 2, `"a"`},
		{"null value", `{"name":null}`, 1, `null`},
		{"number value", `{"name": 12 }`, 1, `12`},
		{"object value", `{"name":{"a":"}"}}`, 1, `{"a":"}"}`},
		{"nested not counted", `{"x":{"name":"a"}}`, 0, ""},
		{"quote in other value", `{"x":"a\"name","name":"c"}`, 1, `"c"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n, v, err := FindMember([]byte(c.body), "name")
			if err != nil {
				t.Fatal(err)
			}
			if n != c.count || string(v) != c.value {
				t.Fatalf("got %d %q, want %d %q", n, v, c.count, c.value)
			}
		})
	}
	if _, _, err := FindMember([]byte(`[1]`), "name"); err == nil {
		t.Fatal("array accepted")
	}
}

func TestJudgeName(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		text   string
		remove bool
		reason string
	}{
		{"plain", `"fix"`, "fix", false, ""},
		{"edges trimmed, inner kept", `"  a  b  "`, "a  b", false, ""},
		{"spaces only", `"   "`, "", true, ""},
		{"empty", `""`, "", true, ""},
		{"tab only", `"\t"`, "", false, NameReasonControlCharacter},
		{"trailing line feed", `"a\n"`, "", false, NameReasonControlCharacter},
		{"inner tab", `"a\tb"`, "", false, NameReasonControlCharacter},
		{"inner line feed", `"a\nb"`, "", false, NameReasonControlCharacter},
		{"inner escape", `"a\u001bb"`, "", false, NameReasonControlCharacter},
		{"delete", `"a\u007fb"`, "", false, NameReasonControlCharacter},
		{"U+2028 escaped", `"a\u2028b"`, "", false, NameReasonControlCharacter},
		{"U+2028 literal", "\"a\u2028b\"", "", false, NameReasonControlCharacter},
		{"U+2029 escaped", `"a\u2029b"`, "", false, NameReasonControlCharacter},
		{"U+202E", "\"a\u202eb\"", "", false, NameReasonControlCharacter},
		{"U+061C", "\"a\u061cb\"", "", false, NameReasonControlCharacter},
		{"U+2066", "\"\u2066a\"", "", false, NameReasonControlCharacter},
		{"U+2069 at end", "\"a\u2069\"", "", false, NameReasonControlCharacter},
		{"80 cells", `"` + strings.Repeat("a", 80) + `"`, strings.Repeat("a", 80), false, ""},
		{"81 cells", `"` + strings.Repeat("a", 81) + `"`, "", false, NameReasonTooLong},
		{"80 wide cells", `"` + strings.Repeat("世", 40) + `"`, strings.Repeat("世", 40), false, ""},
		{"82 wide cells", `"` + strings.Repeat("世", 41) + `"`, "", false, NameReasonTooLong},
		{"80 cells of emoji", `"` + strings.Repeat("\U0001F600", 40) + `"`, strings.Repeat("\U0001F600", 40), false, ""},
		{"over 320 bytes", `"` + strings.Repeat("́", 161) + `"`, "", false, NameReasonTooLong},
		{"spaces trimmed before length", `"` + strings.Repeat(" ", 100) + "a" + strings.Repeat(" ", 100) + `"`, "a", false, ""},
		{"invalid UTF-8", "\"a\xffb\"", "", false, NameReasonMalformed},
		{"truncated UTF-8", "\"a\xe4\xb8\"", "", false, NameReasonMalformed},
		{"lone high surrogate", `"\ud800"`, "", false, NameReasonMalformed},
		{"lone high then text", `"\ud800a"`, "", false, NameReasonMalformed},
		{"lone low surrogate", `"\udc00"`, "", false, NameReasonMalformed},
		{"reversed pair", `"\udc00\ud800"`, "", false, NameReasonMalformed},
		{"proper pair", `"\ud83d\ude00"`, "\U0001F600", false, ""},
		{"proper pair literal", "\"\U0001F600\"", "\U0001F600", false, ""},
		{"U+FFFD itself", "\"a�b\"", "a�b", false, ""},
		{"U+FFFD escaped", `"a\ufffdb"`, "a\ufffdb", false, ""},
		{"null", `null`, "", false, NameReasonMalformed},
		{"number", `12`, "", false, NameReasonMalformed},
		{"object", `{}`, "", false, NameReasonMalformed},
		{"escaped quote and slash", `"a\"\\\/b"`, `a"\/b`, false, ""},
		{"unknown escape", `"\x"`, "", false, NameReasonMalformed},
		{"short unicode escape", `"\u12"`, "", false, NameReasonMalformed},
		{"malformed before control", "\"\t\xff\"", "", false, NameReasonMalformed},
		{"control before length", `"` + strings.Repeat("a", 100) + `\n"`, "", false, NameReasonControlCharacter},
		{"NBSP is kept", "\"\u00a0a\u00a0\"", "\u00a0a\u00a0", false, ""},
		{"escaped NBSP is kept", `"\u00a0a\u00a0"`, "\u00a0a\u00a0", false, ""},
		{"escaped space is trimmed", `"\u0020a\u0020"`, "a", false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text, remove, reason := JudgeName([]byte(c.raw))
			if text != c.text || remove != c.remove || reason != c.reason {
				t.Fatalf("got %q %v %q, want %q %v %q", text, remove, reason, c.text, c.remove, c.reason)
			}
		})
	}
}

func TestFindThenJudge(t *testing.T) {
	_, raw, err := FindMember([]byte(`{"id":"x","name":"A b "}`), "name")
	if err != nil {
		t.Fatal(err)
	}
	if text, _, reason := JudgeName(raw); text != "A b" || reason != "" {
		t.Fatalf("got %q %q", text, reason)
	}
}
