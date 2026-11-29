package tui

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

func encryptedMarker(value string) string {
	sum := sha256.Sum256([]byte(value))
	return fmt.Sprintf("<encrypted content, %d bytes, sha256 %s, not shown>", len(value), hex.EncodeToString(sum[:])[:12])
}

func TestElideEncryptedContentReplacesOnlyTheString(t *testing.T) {
	long := strings.Repeat("A", 40000)
	in := `{"output":[ {"type":"reasoning" ,"encrypted_content" : "` + long + `","n":1.50e+2},` +
		`{"name":"write_file","arguments":"{\"path\":\"a\"}"}]}`
	want := strings.Replace(in, `"`+long+`"`, encryptedMarker(long), 1)
	if got := elideEncryptedContent(in); got != want {
		t.Errorf("got %q", got[:200])
	}
}

func TestElideEncryptedContentKeepsEverythingElse(t *testing.T) {
	a, b := strings.Repeat("x", 65), strings.Repeat("é", 40)
	in := " {\"encrypted_content\":\"" + a + "\" ,\"encrypted_content\" :\n\"" + b + "\",\"s\":\"a\\n\\u00e9\\/\",\"enc\\u0072ypted_content\":\"" + a + "\"} "
	got := elideEncryptedContent(in)
	want := strings.NewReplacer(`"`+a+`"`, encryptedMarker(a), `"`+b+`"`, encryptedMarker(b)).Replace(in)
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
	if !strings.Contains(got, "80 bytes") {
		t.Errorf("length is in decoded bytes: %q", got)
	}
}

func TestElideEncryptedContentLeavesOtherShapesWhole(t *testing.T) {
	long := strings.Repeat("A", 100)
	cases := map[string]string{
		"not json":      `encrypted_content "` + long,
		"truncated":     `{"encrypted_content":"` + long + `"`,
		"trailing":      `{"encrypted_content":"` + long + `"} x`,
		"two values":    `{"encrypted_content":"` + long + `"} {}`,
		"non-string":    `{"encrypted_content":12345678}`,
		"object value":  `{"encrypted_content":{"a":"` + long + `"}}`,
		"64 bytes":      `{"encrypted_content":"` + strings.Repeat("A", 64) + `"}`,
		"in arguments":  `{"arguments":"{\"encrypted_content\":\"` + long + `\"}"}`,
		"in content":    `{"content":"\"encrypted_content\":\"` + long + `\""}`,
		"array element": `{"encrypted_content":["` + long + `"]}`,
		"other key":     `{"encrypted_contents":"` + long + `"}`,
		"top string":    `"` + long + `"`,
	}
	for name, in := range cases {
		if got := elideEncryptedContent(in); got != in {
			t.Errorf("%s: changed to %q", name, got)
		}
	}
	if got := elideEncryptedContent(`{"encrypted_content":"` + strings.Repeat("A", 65) + `"}`); !strings.Contains(got, "65 bytes") {
		t.Errorf("65 bytes not replaced: %q", got)
	}
}

func TestElideEncryptedContentEachStringOwnMarker(t *testing.T) {
	a, b := strings.Repeat("a", 70), strings.Repeat("b", 90)
	got := elideEncryptedContent(`[{"encrypted_content":"` + a + `"},{"encrypted_content":"` + b + `"}]`)
	if want := `[{"encrypted_content":` + encryptedMarker(a) + `},{"encrypted_content":` + encryptedMarker(b) + `}]`; got != want {
		t.Errorf("got %q", got)
	}
}

func TestElideEncryptedContentDeepAndLarge(t *testing.T) {
	deep := strings.Repeat("[", 100000) + `"encrypted_content"` + strings.Repeat("]", 100000)
	if got := elideEncryptedContent(deep); got != deep {
		t.Error("deep output changed")
	}
	deepObj := strings.Repeat(`{"encrypted_content":`, 1000) + `"` + strings.Repeat("A", 100) + `"` + strings.Repeat("}", 1000)
	if got := elideEncryptedContent(deepObj); got != deepObj {
		t.Error("deep object output changed")
	}
	big := `{"encrypted_content":"` + strings.Repeat("z", 2<<20) + `"}`
	if got := elideEncryptedContent(big); !strings.Contains(got, "2097152 bytes") {
		t.Errorf("large output not replaced: %.80s", got)
	}
}

func TestTranscriptDrawsMarkerForAttemptsOnly(t *testing.T) {
	long := strings.Repeat("Q", 500)
	body := `{"encrypted_content":"` + long + `"}`
	s := NewState()
	s.Attempts["a1"] = AttemptInfo{ID: "a1", TurnID: "t1", Participant: "p", Phase: "author", Status: "complete"}
	in := transcriptInput{content: NewContentCache(), items: []wire.TranscriptItem{
		{ID: "a1", Ref: "attempt:a1", ByteLen: int64(len(body))},
		{ID: "m1", Ref: "msg:m1", ByteLen: int64(len(body))},
	}}
	in.content.Store("attempt:a1", body, nil)
	in.content.Store("msg:m1", body, nil)
	if got := bodyText(s, in, in.items[0]); got != `{"encrypted_content":`+encryptedMarker(long)+`}` {
		t.Errorf("attempt body %q", got)
	}
	if got := bodyText(s, in, in.items[1]); got != body {
		t.Errorf("message body changed: %.60q", got)
	}
	if got := in.content.Get("attempt:a1").Data; got != body {
		t.Error("cache changed")
	}
}
