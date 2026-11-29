package mcp

import (
	"reflect"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/candidate"
)

func testEffects() []Effect {
	return []Effect{
		{ID: "e1", Server: "files", Identity: strings.Repeat("a", 64), Tool: "write", Pin: strings.Repeat("b", 64), ArgumentsSHA256: strings.Repeat("c", 64)},
		{ID: "e2", Server: "mail", Identity: strings.Repeat("d", 64), Tool: "send", Pin: strings.Repeat("e", 64), ArgumentsSHA256: strings.Repeat("f", 64)},
	}
}

func candidateHash(t *testing.T, effects []Effect) string {
	t.Helper()
	eh, err := EffectsHash(effects)
	if err != nil {
		t.Fatal(err)
	}
	h, err := candidate.Hash(candidate.Identity{
		ManifestHash: "m", TurnID: "t", AuthorAttemptID: "a", Content: []byte("x"), EffectsHash: eh,
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestEffectsChangeCandidateHash(t *testing.T) {
	base := candidateHash(t, testEffects())
	mutations := map[string]func([]Effect){
		"argument": func(e []Effect) { e[0].ArgumentsSHA256 = strings.Repeat("0", 64) },
		"order":    func(e []Effect) { e[0], e[1] = e[1], e[0] },
		"pin":      func(e []Effect) { e[1].Pin = "other" },
		"identity": func(e []Effect) { e[0].Identity = "other" },
		"remove":   func(e []Effect) {},
	}
	for name, mut := range mutations {
		e := testEffects()
		mut(e)
		if name == "remove" {
			e = e[:1]
		}
		if candidateHash(t, e) == base {
			t.Errorf("changing %s did not change the candidate hash", name)
		}
	}
	if candidateHash(t, nil) == base {
		t.Error("staged effects must differ from none")
	}
}

func TestEffectsNoneWhenEmpty(t *testing.T) {
	h, err := EffectsHash(nil)
	if err != nil || h != "" {
		t.Fatalf("EffectsHash(nil) = %q, %v", h, err)
	}
}

func TestEffectsDocumentFraming(t *testing.T) {
	doc, err := EffectsDocument(testEffects()[:1])
	if err != nil {
		t.Fatal(err)
	}
	want := "syndic-effects/v1\neffect 2\ne1\nserver 5\nfiles\nidentity 64\n" + strings.Repeat("a", 64) +
		"\ntool 5\nwrite\npin 64\n" + strings.Repeat("b", 64) + "\narguments 64\n" + strings.Repeat("c", 64) + "\n"
	if string(doc) != want {
		t.Errorf("document = %q, want %q", doc, want)
	}
}

func TestEffectsRoundTrip(t *testing.T) {
	for _, in := range [][]Effect{nil, testEffects()[:1], testEffects()} {
		doc, err := EffectsDocument(in)
		if err != nil {
			t.Fatal(err)
		}
		out, err := ParseEffects(doc)
		if err != nil {
			t.Fatal(err)
		}
		if len(in) == 0 && len(out) == 0 {
			continue
		}
		if !reflect.DeepEqual(in, out) {
			t.Errorf("round trip: got %+v, want %+v", out, in)
		}
	}
}

func TestEffectWithLineFeedCannotExist(t *testing.T) {
	for _, mut := range []func(*Effect){
		func(e *Effect) { e.Server = "fi\nles" },
		func(e *Effect) { e.Tool = "wri\nte" },
		func(e *Effect) { e.ID = "e\n1" },
		func(e *Effect) { e.Identity = "a\nb" },
		func(e *Effect) { e.Pin = "a\nb" },
	} {
		e := testEffects()[0]
		mut(&e)
		if err := e.Validate(); err == nil {
			t.Errorf("effect %+v accepted", e)
		}
		if _, err := EffectsDocument([]Effect{e}); err == nil {
			t.Errorf("document written for %+v", e)
		}
		if _, err := EffectsHash([]Effect{e}); err == nil {
			t.Errorf("hash computed for %+v", e)
		}
	}
}

func TestParseEffectsRejectsMalformed(t *testing.T) {
	good, _ := EffectsDocument(testEffects())
	for name, doc := range map[string]string{
		"no header":   strings.TrimPrefix(string(good), EffectsHeader+"\n"),
		"truncated":   string(good[:len(good)-5]),
		"wrong order": strings.Replace(string(good), "server 5", "tool 5", 1),
		"extra":       string(good) + "effect 2\ne3\n",
		"leading 0":   strings.Replace(string(good), "effect 2", "effect 02", 1),
	} {
		if _, err := ParseEffects([]byte(doc)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
