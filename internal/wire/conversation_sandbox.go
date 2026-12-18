package wire

// ConversationSandboxRequest reads (OptOut nil), sets or removes a
// conversation's sandbox opt-out (v26 delta, section 3). The engine reads the
// body from its own bytes, not through this type.
type ConversationSandboxRequest struct {
	ID     string `json:"id"`
	OptOut *bool  `json:"opt_out,omitempty"`
}

// ConversationSandboxReply is the reply to a read and to a set alike. Every
// member is always present. OptOut is the stored state after the request; Seq
// is the seq of the newest row, 0 when there is none; Permitted is the
// roster's tools.exec.conversation_opt_out and RosterSandbox its
// tools.exec.sandbox; NextTurn is what a turn submitted now would be recorded
// as, "required" or "none".
type ConversationSandboxReply struct {
	ConversationID string `json:"conversation_id"`
	OptOut         bool   `json:"opt_out"`
	Seq            int64  `json:"seq"`
	Permitted      bool   `json:"permitted"`
	RosterSandbox  string `json:"roster_sandbox"`
	NextTurn       string `json:"next_turn"`
}

// EvConversationSandboxChanged is the conversation_sandbox_changed event,
// sent when a row is written.
type EvConversationSandboxChanged struct {
	ConversationID string `json:"conversation_id"`
	OptOut         bool   `json:"opt_out"`
	Seq            int64  `json:"seq"`
}
