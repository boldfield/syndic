package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

var (
	keyCtrlC = tea.KeyMsg{Type: tea.KeyCtrlC}
	keyCtrlD = tea.KeyMsg{Type: tea.KeyCtrlD}
)

func hasNotice(a *App) bool {
	return strings.Contains(ansi.Strip(a.View()), exitNotice)
}

// armOnce presses key, which must arm the exit and show the notice without quitting.
func armOnce(t *testing.T, a *App, key tea.KeyMsg) {
	t.Helper()
	if cmd := press(a, key); isQuit(cmd) {
		t.Fatalf("%s quit on the first press", key)
	}
	if !a.exitArmed || !hasNotice(a) {
		t.Fatalf("%s did not arm: armed=%v notice=%v", key, a.exitArmed, hasNotice(a))
	}
}

// armQuietly presses key where a form fills the input region and the notice
// is not drawn yet.
func armQuietly(t *testing.T, a *App, key tea.KeyMsg) {
	t.Helper()
	if cmd := press(a, key); isQuit(cmd) || !a.exitArmed {
		t.Fatalf("%s: quit=%v armed=%v", key, isQuit(cmd), a.exitArmed)
	}
}

func TestExitTakesTwoPressesInEitherOrder(t *testing.T) {
	for _, keys := range [][2]tea.KeyMsg{{keyCtrlD, keyCtrlD}, {keyCtrlC, keyCtrlC}, {keyCtrlC, keyCtrlD}, {keyCtrlD, keyCtrlC}} {
		a := offlineApp(t)
		armOnce(t, a, keys[0])
		if cmd := press(a, keys[1]); !isQuit(cmd) {
			t.Errorf("%s then %s did not detach", keys[0], keys[1])
		}
	}
}

func TestExitNoticeIsCutAtTheWidth(t *testing.T) {
	a := offlineApp(t)
	a.Update(resizeMsg(40, 24))
	press(a, keyCtrlD)
	if !a.exitArmed || !strings.Contains(ansi.Strip(a.View()), exitNotice[:40]) || hasNotice(a) {
		t.Errorf("notice not cut at 40 columns:\n%s", ansi.Strip(a.View()))
	}
}

func TestExitArmedLetterDisarmsAndIsTyped(t *testing.T) {
	a := offlineApp(t)
	armOnce(t, a, keyCtrlD)
	typeRunes(a, "x")
	if a.exitArmed || hasNotice(a) || a.input.Value() != "x" {
		t.Fatalf("armed=%v notice=%v input=%q", a.exitArmed, hasNotice(a), a.input.Value())
	}
	press(a, ctrl(tea.KeyCtrlC))
	armOnce(t, a, keyCtrlD)
}

func TestExitNonEmptyInputNeverArms(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "abc")
	press(a, ctrl(tea.KeyHome))
	press(a, keyCtrlD)
	if a.exitArmed {
		t.Fatal("ctrl+d on text armed")
	}
	press(a, keyCtrlC)
	if a.exitArmed || a.input.Value() != "" {
		t.Fatal("ctrl+c on text armed or did not clear")
	}
	armOnce(t, a, keyCtrlC)
}

func TestExitArmedStatesKeepEverythingAsItWas(t *testing.T) {
	answered := false
	tests := []struct {
		name  string
		setup func(t *testing.T) *App
		state func(a *App) string
	}{
		{"question", func(t *testing.T) *App {
			a := offlineApp(t)
			a.ask(&question{lines: []string{"drop?"}, yes: func(*App) tea.Cmd { answered = true; return nil }, no: func(*App) tea.Cmd { answered = true; return nil }})
			return a
		}, func(a *App) string {
			if a.question == nil {
				return "closed"
			}
			return "open"
		}},
		{"confirmation", func(t *testing.T) *App {
			a := offlineApp(t)
			a.confirm = &releasePrompt{pool: "default"}
			a.setPrompt(reasonPrompt)
			return a
		}, func(a *App) string {
			return a.input.Prompt + "|" + a.input.Value() + "|" + string(rune('0'+b2i(a.confirm != nil)))
		}},
		{"chooser", func(t *testing.T) *App {
			a := chooserApp(t)
			a.conv.filter = "b"
			a.resetSel()
			return a
		}, func(a *App) string {
			if a.conv == nil {
				return "closed"
			}
			return a.conv.filter + "|" + selectedID(a)
		}},
		{"panel", func(t *testing.T) *App {
			a := offlineApp(t)
			typeRunes(a, "/help")
			press(a, ctrl(tea.KeyEnter))
			press(a, ctrl(tea.KeyPgDown))
			return a
		}, func(a *App) string {
			return strings.Join(a.panel, "\n")[:20] + "|" + string(rune('0'+a.panelRow))
		}},
		{"drawer", func(t *testing.T) *App {
			a := chatApp(t)
			addTurn(a, "t1", 1, "approved", "q1", "answer one")
			addTurn(a, "t2", 2, "approved", "q2", "answer two")
			a.openDrawer(1)
			for range 10 {
				a.update(drawerFrameMsg{})
			}
			return a
		}, func(a *App) string {
			return a.reviewsDrawer.selectedTurnID() + "|" + string(rune('0'+a.reviewsDrawer.selectedRound)) + "|" + string(rune('0'+b2i(a.reviewsDrawer.IsOpen())))
		}},
	}
	for _, tc := range tests {
		for _, key := range []tea.KeyMsg{keyCtrlC, keyCtrlD} {
			t.Run(tc.name+"/"+key.String(), func(t *testing.T) {
				a := tc.setup(t)
				a.input.SetValue("")
				before := tc.state(a)
				armOnce(t, a, key)
				if after := tc.state(a); after != before {
					t.Fatalf("state changed: %q -> %q", before, after)
				}
				if cmd := press(a, key); !isQuit(cmd) {
					t.Fatal("second press did not detach")
				}
				if answered {
					t.Fatal("a question was answered")
				}
			})
		}
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestExitApplyPromptsOpenOverEmptyInputStayOpen(t *testing.T) {
	// The Huh form.
	a := colourApplyRig(t, &applyEngine{})
	armQuietly(t, a, keyCtrlC)
	if a.applyForm == nil || a.applyForm.huhForm == nil {
		t.Fatal("the apply form closed on the first press")
	}
	if cmd := press(a, keyCtrlD); !isQuit(cmd) {
		t.Fatal("second press did not detach")
	}
	// The one-line prompt.
	a, _ = applyRig(t, &applyEngine{})
	a.terminalCapabilities.Color = false
	typeRunes(a, "/apply")
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyEnter}))
	if a.applyForm == nil || a.applyForm.huhForm != nil {
		t.Fatal("no one-line apply prompt")
	}
	armQuietly(t, a, keyCtrlD)
	if a.applyForm == nil {
		t.Fatal("the apply prompt closed on the first press")
	}
	if cmd := press(a, keyCtrlC); !isQuit(cmd) {
		t.Fatal("second press did not detach")
	}
}

func TestExitApplyPromptOverTextClosesAndDoesNotArm(t *testing.T) {
	a := colourApplyRig(t, &applyEngine{})
	a.input.SetValue("text")
	press(a, keyCtrlC)
	if a.applyForm != nil || a.exitArmed || a.input.Value() != "" {
		t.Fatalf("form=%v armed=%v input=%q", a.applyForm != nil, a.exitArmed, a.input.Value())
	}
}

func TestExitReasonFormArmsAndTheSecondPressSkipsTheForm(t *testing.T) {
	a := bandApp(t, 100, 40)
	runCmd(t, a, openReasonForm(a, []string{"override turn t0?"}, &overridePrompt{turn: "t0"}))
	if a.reasonForm == nil {
		t.Fatal("no reason form")
	}
	if cmd := press(a, keyCtrlD); isQuit(cmd) || !a.exitArmed || a.reasonForm == nil {
		t.Fatalf("first press: armed=%v form=%v", a.exitArmed, a.reasonForm != nil)
	}
	a.update(struct{ own string }{"form message"})
	if !a.exitArmed {
		t.Fatal("a message the form sends itself disarmed")
	}
	if cmd := press(a, keyCtrlC); !isQuit(cmd) {
		t.Fatal("second press did not detach")
	}
}

func TestExitApplyFormMessageDoesNotDisarm(t *testing.T) {
	a := colourApplyRig(t, &applyEngine{})
	armQuietly(t, a, keyCtrlD)
	a.update(struct{ own string }{"form message"})
	if !a.exitArmed {
		t.Fatal("a form message disarmed")
	}
	if cmd := press(a, keyCtrlD); !isQuit(cmd) {
		t.Fatal("second press did not detach")
	}
}

func TestExitQuestionArrivingWhileArmedIsNotAnswered(t *testing.T) {
	a := offlineApp(t)
	armOnce(t, a, keyCtrlC)
	answered := false
	a.ask(&question{lines: []string{"?"}, yes: func(*App) tea.Cmd { answered = true; return nil }, no: func(*App) tea.Cmd { answered = true; return nil }})
	if cmd := press(a, keyCtrlD); !isQuit(cmd) || answered {
		t.Fatalf("quit=%v answered=%v", isQuit(cmd), answered)
	}
}

func TestExitNotDisarmedByEventsResizeMouseOrReply(t *testing.T) {
	a := offlineApp(t)
	armOnce(t, a, keyCtrlD)
	a.Update(eventMsg{gen: a.gen})
	a.Update(resizeMsg(100, 30))
	a.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress, X: 3, Y: 3})
	a.Update(tickMsg{})
	if !a.exitArmed || !hasNotice(a) {
		t.Fatal("an engine event, resize, mouse event or tick disarmed")
	}
	// A delayed successful reply clears the input.
	a.input.SetValue("draft")
	a.Update(submitMsg{sub: submission{input: "draft"}, turnID: "t9", conversationID: "c1"})
	if a.input.Value() != "" || !a.exitArmed {
		t.Fatalf("input=%q armed=%v after the reply", a.input.Value(), a.exitArmed)
	}
	if cmd := press(a, keyCtrlD); !isQuit(cmd) {
		t.Fatal("next press did not detach")
	}
}

func refuseUnknownCommand(t *testing.T, a *App) {
	t.Helper()
	typeRunes(a, "/zzznotacommand")
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyEnter}))
	if a.refusal == "" {
		t.Fatal("an unknown command left no refusal")
	}
	a.input.SetValue("")
}

func TestExitRefusalFromBeforeArmingComesBack(t *testing.T) {
	a := offlineApp(t)
	refuseUnknownCommand(t, a)
	refusal := a.refusal
	if !strings.Contains(ansi.Strip(a.View()), refusal) {
		t.Fatal("the refusal is not shown before arming")
	}
	armOnce(t, a, keyCtrlD)
	if strings.Contains(ansi.Strip(a.View()), refusal) || a.refusal != refusal {
		t.Fatal("the refusal was not covered and kept")
	}
	press(a, tea.KeyMsg{Type: tea.KeyLeft})
	if hasNotice(a) || !strings.Contains(ansi.Strip(a.View()), refusal) {
		t.Fatal("the original refusal is not shown again after disarming")
	}
}

func TestExitRefusalArrivingWhileArmedIsShownAfterDisarming(t *testing.T) {
	a := offlineApp(t)
	armOnce(t, a, keyCtrlD)
	a.refusal = "arrived while armed"
	if strings.Contains(ansi.Strip(a.View()), a.refusal) || !hasNotice(a) {
		t.Fatal("a refusal arriving while armed replaced the notice")
	}
	press(a, tea.KeyMsg{Type: tea.KeyLeft})
	if hasNotice(a) || !strings.Contains(ansi.Strip(a.View()), "arrived while armed") {
		t.Fatal("the refusal is not shown after disarming")
	}
}

func TestExitClipboardTextDisarms(t *testing.T) {
	a := offlineApp(t)
	press(a, ctrl(tea.KeyCtrlV))
	armOnce(t, a, keyCtrlC)
	// The paste message's type is private to the text area: drive the same path.
	a.disarmOnInputChange(func() tea.Cmd { return nil })
	if !a.exitArmed {
		t.Fatal("a clipboard read that returned nothing disarmed")
	}
	a.disarmOnInputChange(func() tea.Cmd { a.input.InsertString("pasted"); return nil })
	if a.exitArmed || hasNotice(a) || a.input.Value() != "pasted" {
		t.Fatalf("armed=%v notice=%v input=%q", a.exitArmed, hasNotice(a), a.input.Value())
	}
	press(a, ctrl(tea.KeyHome))
	if cmd := press(a, keyCtrlD); isQuit(cmd) || a.exitArmed || a.input.Value() != "asted" {
		t.Fatalf("ctrl+d after the paste: quit=%v armed=%v input=%q", isQuit(cmd), a.exitArmed, a.input.Value())
	}
}

func TestExitHelpStatesTheTwoPressRule(t *testing.T) {
	for _, l := range keyHelp {
		if strings.HasPrefix(l, "Ctrl+C") || strings.HasPrefix(l, "Ctrl+D") {
			if !strings.Contains(l, "twice") {
				t.Errorf("help line %q lacks the two-press rule", l)
			}
		}
	}
}

func TestExitOverNonEmptyInputNeverArms(t *testing.T) {
	for _, key := range []tea.KeyMsg{keyCtrlC, keyCtrlD} {
		t.Run("drawer/"+key.String(), func(t *testing.T) {
			a := chatApp(t)
			addTurn(a, "t1", 1, "approved", "q1", "answer one")
			a.openDrawer(0)
			for range 10 {
				a.update(drawerFrameMsg{})
			}
			a.input.SetValue("draft")
			if cmd := press(a, key); isQuit(cmd) || a.exitArmed || !a.reviewsDrawer.IsOpen() || a.input.Value() != "draft" {
				t.Fatalf("quit=%v armed=%v open=%v input=%q", isQuit(cmd), a.exitArmed, a.reviewsDrawer.IsOpen(), a.input.Value())
			}
		})
		t.Run("chooser/"+key.String(), func(t *testing.T) {
			a := chooserApp(t)
			a.input.SetValue("draft")
			if cmd := press(a, key); isQuit(cmd) || a.exitArmed || a.conv == nil {
				t.Fatalf("quit=%v armed=%v chooser=%v", isQuit(cmd), a.exitArmed, a.conv != nil)
			}
			if key.Type == tea.KeyCtrlC && a.input.Value() != "" {
				t.Fatalf("ctrl+c left %q", a.input.Value())
			}
		})
		t.Run("commandlist/"+key.String(), func(t *testing.T) {
			a := offlineApp(t)
			typeRunes(a, "/he")
			if !a.commandListOpen() {
				t.Fatal("no command list")
			}
			if cmd := press(a, key); isQuit(cmd) || a.exitArmed {
				t.Fatalf("quit=%v armed=%v", isQuit(cmd), a.exitArmed)
			}
			if key.Type == tea.KeyCtrlC && a.input.Value() != "" {
				t.Fatalf("ctrl+c left %q", a.input.Value())
			}
		})
		t.Run("applyform/"+key.String(), func(t *testing.T) {
			e := &applyEngine{}
			a := colourApplyRig(t, e)
			a.input.SetValue("text")
			if cmd := press(a, key); isQuit(cmd) || a.exitArmed || a.applyForm != nil {
				t.Fatalf("quit=%v armed=%v form=%v", isQuit(cmd), a.exitArmed, a.applyForm != nil)
			}
			if ap, di := e.sent(); len(ap)+len(di) != 0 {
				t.Fatalf("a request was sent: %v %v", ap, di)
			}
		})
		t.Run("applyprompt/"+key.String(), func(t *testing.T) {
			e := &applyEngine{}
			a, _ := applyRig(t, e)
			a.terminalCapabilities.Color = false
			typeRunes(a, "/apply")
			runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyEnter}))
			if a.applyForm == nil || a.applyForm.huhForm != nil {
				t.Fatal("no one-line apply prompt")
			}
			a.input.SetValue("text")
			if cmd := press(a, key); isQuit(cmd) || a.exitArmed || a.applyForm != nil {
				t.Fatalf("quit=%v armed=%v form=%v", isQuit(cmd), a.exitArmed, a.applyForm != nil)
			}
			if ap, di := e.sent(); len(ap)+len(di) != 0 {
				t.Fatalf("a request was sent: %v %v", ap, di)
			}
		})
	}
}
