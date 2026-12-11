package tui

import "testing"

const loadingRefusal = "the conversation is loading; nothing sent"

// TestFirstLoadRefusesApplyAndDiscardOffChangesTab covers case 14: off the
// changes tab, during a first load, both commands send nothing, begin no read
// and say the conversation is loading, before every other refusal.
func TestFirstLoadRefusesApplyAndDiscardOffChangesTab(t *testing.T) {
	for _, tb := range []tab{tabChat, tabTranscript, tabParticipants} {
		for _, cmd := range []string{"/apply", "/discard"} {
			a := chatRig(t, 100, 30)
			openHeld(a, "convB", "t1", "t2")
			goTab(t, a, tb)
			seq := a.readSeq
			if c := dispatch(a, cmd); c != nil {
				t.Fatalf("tab %d %s returned a command", tb, cmd)
			}
			if a.refusal != loadingRefusal || a.applyForm != nil || a.readSeq != seq {
				t.Fatalf("tab %d %s: refusal %q form %v reads begun %d", tb, cmd, a.refusal, a.applyForm != nil, a.readSeq-seq)
			}
			// Precedence over "engine: not connected".
			a.cl = nil
			a.refusal = ""
			dispatch(a, cmd)
			if a.refusal != loadingRefusal {
				t.Fatalf("tab %d %s disconnected: %q", tb, cmd, a.refusal)
			}
		}
	}
}

func TestFirstLoadRefusalPrecedesNoTurn(t *testing.T) {
	for _, cmd := range []string{"/apply", "/discard"} {
		a := chatRig(t, 100, 30)
		openHeld(a, "convB", "t1")
		a.state.Turns = nil
		dispatch(a, cmd)
		if a.refusal != loadingRefusal {
			t.Fatalf("%s: %q", cmd, a.refusal)
		}
	}
}

func TestFirstLoadChangesTabCommandsNotRefused(t *testing.T) {
	for _, cmd := range []string{"/apply", "/discard"} {
		a := chatRig(t, 100, 30)
		openHeld(a, "convB", "t1")
		goTab(t, a, tabChanges)
		dispatch(a, cmd)
		if a.refusal == loadingRefusal {
			t.Fatalf("%s refused on the changes tab", cmd)
		}
	}
}

func TestFirstLoadCommandsWorkAfterEndAndAfterNew(t *testing.T) {
	for _, cmd := range []string{"/apply", "/discard"} {
		a := chatRig(t, 100, 30)
		openHeld(a, "convB", "t1")
		dispatch(a, "/new")
		a.refusal = ""
		dispatch(a, cmd)
		if a.refusal == loadingRefusal {
			t.Fatalf("%s refused after /new", cmd)
		}
		b := chatRig(t, 100, 30)
		openHeld(b, "convB", "t1")
		endFirstLoad(b)
		b.refusal = ""
		dispatch(b, cmd)
		if b.refusal == loadingRefusal {
			t.Fatalf("%s refused after the first load ended", cmd)
		}
	}
}
