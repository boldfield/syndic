package sandbox

import (
	"context"
	"testing"
)

func TestFakeUnconfinedReportsNoneAndRecordsStartsUnconfined(t *testing.T) {
	conf := NewFake(Caps(F, D), FakeScript{}, FakeScript{})
	unconf := NewFakeUnconfined(FakeScript{})
	if unconf.Name() != NoneName {
		t.Fatalf("name %q, want %q", unconf.Name(), NoneName)
	}
	if caps, _ := unconf.Capabilities(); caps != Caps(D) {
		t.Fatalf("capabilities %v, want {D}", caps)
	}
	for i, b := range []*Fake{conf, unconf, conf} {
		p, err := b.Start(context.Background(), Spec{Argv: []string{"sh", string(rune('a' + i))}})
		if err != nil {
			t.Fatal(err)
		}
		_ = p
	}
	got := StartsConfined(conf, unconf)
	want := []bool{true, false, true}
	if len(got) != len(want) {
		t.Fatalf("%d starts, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].Confined != w || got[i].Spec.Argv[1] != string(rune('a'+i)) {
			t.Errorf("start %d = %+v, want confined %v in order", i, got[i], w)
		}
	}
}
