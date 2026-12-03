package engine

// earlierInputs returns the input of each turn in the open turn's history
// document, in the document's order, and nothing else of those turns. A turn
// with no history gives none.
func (t *openTurn) earlierInputs() []string {
	if t.history == nil {
		return nil
	}
	turns := t.history.Included()
	if len(turns) == 0 {
		return nil
	}
	inputs := make([]string, len(turns))
	for i, turn := range turns {
		inputs[i] = string(turn.Input)
	}
	return inputs
}
