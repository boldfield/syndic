package engine

import "testing"

func TestIsOpenAsksForItsOwnTurn(t *testing.T) {
	a, b := &openTurn{}, &openTurn{}
	e := &Engine{open: a}
	if !e.isOpen(a) || e.isOpen(b) || e.isOpen(nil) {
		t.Fatal("isOpen must hold only for the open turn")
	}
	e.open = nil
	if e.isOpen(a) || e.isOpen(nil) {
		t.Fatal("no turn is open")
	}
}
