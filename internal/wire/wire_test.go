package wire

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func ptrString(s string) *string {
	return &s
}

func TestFrameRoundTrip(t *testing.T) {
	f := Frame{
		V:    ProtocolVersion,
		ID:   "test-id",
		Type: "submit",
		Body: json.RawMessage(`{"key":"value"}`),
	}

	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.Write(f); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	r := NewReader(&buf)
	f2, err := r.Read()
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}

	if f2.V != f.V || f2.ID != f.ID || f2.Type != f.Type {
		t.Errorf("Frame mismatch: %+v vs %+v", f, f2)
	}
	if !bytes.Equal(f2.Body, f.Body) {
		t.Errorf("Body mismatch: %s vs %s", f2.Body, f.Body)
	}
}

func TestFrameRoundTripWithLargeBody(t *testing.T) {
	// Test round-trip with a large non-trivial body
	// Create a large encoded binary content (like a content page)
	largeData := make([]byte, 100000)
	for i := range largeData {
		largeData[i] = byte(i % 256)
	}
	encodedData := EncodePage(largeData)

	reply := ContentReply{
		Ref:    "test-ref",
		Offset: 0,
		Data:   encodedData,
		Total:  int64(len(largeData)),
		SHA256: "abc123",
	}

	f := Frame{
		V:    ProtocolVersion,
		ID:   "large-test",
		Type: "content",
	}
	var err error
	f.Body, err = json.Marshal(reply)
	if err != nil {
		t.Fatalf("Failed to marshal reply: %v", err)
	}

	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.Write(f); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	r := NewReader(&buf)
	f2, err := r.Read()
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}

	if f2.V != ProtocolVersion || f2.ID != "large-test" || f2.Type != "content" {
		t.Errorf("Frame mismatch: %+v vs %+v", f, f2)
	}
	if !bytes.Equal(f2.Body, f.Body) {
		t.Errorf("Body mismatch in length: %d vs %d", len(f2.Body), len(f.Body))
	}
}

func TestFrameAtMaxSize(t *testing.T) {
	// Test that a frame exactly at MaxFrameBytes is written successfully
	// Frame structure: {"v":2,"id":"...","type":"...","body":"..."}
	// We need to construct a body such that the entire frame is exactly MaxFrameBytes long

	exactFrame, _ := buildExactFrame(t)

	// Write the exact-sized frame - should succeed
	var buf1 bytes.Buffer
	w1 := NewWriter(&buf1)
	if err := w1.Write(exactFrame); err != nil {
		t.Fatalf("Failed to write frame at exactly MaxFrameBytes: %v", err)
	}
	if buf1.Len() != MaxFrameBytes {
		t.Errorf("Exact frame size mismatch: got %d bytes, expected %d", buf1.Len(), MaxFrameBytes)
	}

	// Now test one byte over - should fail and write nothing
	overFrame := exactFrame
	overFrame.Body = json.RawMessage(`"` + strings.Repeat("a", len(exactFrame.Body)-1) + `"`)

	var buf2 bytes.Buffer
	w2 := NewWriter(&buf2)
	if err := w2.Write(overFrame); err != ErrFrameTooLarge {
		t.Errorf("Expected ErrFrameTooLarge for frame over MaxFrameBytes, got %v", err)
	}
	if buf2.Len() != 0 {
		t.Error("Bytes should not be written for oversized frame")
	}

	// Test frame significantly over MaxFrameBytes - should fail
	oversizePadding := make([]byte, MaxFrameBytes)
	for i := range oversizePadding {
		oversizePadding[i] = 'b'
	}

	f3 := Frame{
		ID:   "id",
		Type: "content",
		Body: json.RawMessage(fmt.Sprintf(`{"data":"%s"}`, string(oversizePadding))),
	}
	var buf3 bytes.Buffer
	w3 := NewWriter(&buf3)

	if err := w3.Write(f3); err != ErrFrameTooLarge {
		t.Errorf("Expected ErrFrameTooLarge for massively oversized frame, got %v", err)
	}
	if buf3.Len() != 0 {
		t.Error("Bytes should not be written for massively oversized frame")
	}
}

type boundedCountingReader struct {
	r     io.Reader
	count int
	limit int
}

func (bcr *boundedCountingReader) Read(p []byte) (int, error) {
	if bcr.count >= bcr.limit {
		return 0, io.EOF
	}
	maxRead := bcr.limit - bcr.count
	if len(p) > maxRead {
		p = p[:maxRead]
	}
	n, err := bcr.r.Read(p)
	bcr.count += n
	return n, err
}

func TestReaderExactMaxSize(t *testing.T) {
	// Create a valid JSON frame that is exactly MaxFrameBytes long (including newline)
	// This should be read successfully

	_, encoded := buildExactFrame(t)

	r := NewReader(bytes.NewReader(encoded))
	f, err := r.Read()
	if err != nil {
		t.Fatalf("Failed to read frame at exactly MaxFrameBytes: %v", err)
	}
	if f.Type != "content" {
		t.Errorf("Frame type mismatch: got %s, expected content", f.Type)
	}
}

func TestReaderLargeLine(t *testing.T) {
	// Create a 2 MiB line and track consumption
	twoMiB := 2 * 1024 * 1024
	line := make([]byte, twoMiB)
	for i := range line {
		line[i] = 'x'
	}
	line = append(line, '\n')

	// Wrapped reader that tracks bytes read and limits them to ~1.1 MiB
	cr := &boundedCountingReader{
		r:     bytes.NewReader(line),
		limit: MaxFrameBytes + 1024*100,
	}

	r := NewReader(cr)
	_, err := r.Read()
	if err != ErrFrameTooLarge {
		t.Errorf("Expected ErrFrameTooLarge, got %v", err)
	}

	if cr.count > MaxFrameBytes+1024*100 {
		t.Errorf("Reader consumed too much: %d bytes (should be <= ~1.1 MiB)", cr.count)
	}

	// Reader should be marked as unusable
	_, err = r.Read()
	if err != ErrFrameTooLarge {
		t.Errorf("After error, expected ErrFrameTooLarge, got %v", err)
	}
}

func TestReaderRejectsVersion(t *testing.T) {
	line := `{"v":1,"type":"test"}`
	r := NewReader(strings.NewReader(line + "\n"))
	_, err := r.Read()
	if err == nil {
		t.Error("Expected error for v:1")
	}
}

func TestReaderRejectsArray(t *testing.T) {
	line := `[]`
	r := NewReader(strings.NewReader(line + "\n"))
	_, err := r.Read()
	if err == nil {
		t.Error("Expected error for JSON array")
	}
}

func TestReaderRejectsNonJSON(t *testing.T) {
	line := `not json at all`
	r := NewReader(strings.NewReader(line + "\n"))
	_, err := r.Read()
	if err == nil {
		t.Error("Expected error for non-JSON")
	}
}

func TestReaderIgnoresUnknownMembers(t *testing.T) {
	line := `{"v":2,"id":"test","type":"status","unknown_field":"should_be_ignored"}`
	r := NewReader(strings.NewReader(line + "\n"))
	f, err := r.Read()
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}
	if f.ID != "test" || f.Type != "status" {
		t.Errorf("Fields not decoded correctly: %+v", f)
	}
}

func TestContentPageEncoding(t *testing.T) {
	// Test with 262144 bytes of worst-case escaping
	raw := make([]byte, 262144)
	for i := range raw {
		// Mix of quotes, backslashes, and control characters
		switch i % 4 {
		case 0:
			raw[i] = '"'
		case 1:
			raw[i] = '\\'
		case 2:
			raw[i] = '\n'
		case 3:
			raw[i] = '\x00'
		}
	}

	encoded := EncodePage(raw)
	decoded, err := DecodePage(encoded)
	if err != nil {
		t.Fatalf("DecodePage failed: %v", err)
	}
	if !bytes.Equal(raw, decoded) {
		t.Error("Round-trip failed")
	}

	// Check that encoded frame is under 512 KiB
	reply := ContentReply{
		Ref:    "test",
		Offset: 0,
		Data:   encoded,
		Total:  int64(len(raw)),
		SHA256: "fake",
	}
	frame, err := NewReply("test", reply)
	if err != nil {
		t.Fatalf("NewReply failed: %v", err)
	}
	fullEncoded, err := json.Marshal(frame)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	fullEncoded = append(fullEncoded, '\n')

	if len(fullEncoded) > 512*1024 {
		t.Errorf("Frame size %d exceeds 512 KiB limit", len(fullEncoded))
	}

	// Test encoding through Writer
	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.Write(frame); err != nil {
		t.Fatalf("Writer.Write failed: %v", err)
	}
	if buf.Len() > 512*1024 {
		t.Errorf("Written frame size %d exceeds 512 KiB limit", buf.Len())
	}
}

func TestDecodePage(t *testing.T) {
	// Test with invalid UTF-8
	raw := []byte{0xFF, 0xFE, 0xFD, 'h', 'e', 'l', 'l', 'o'}
	encoded := EncodePage(raw)
	decoded, err := DecodePage(encoded)
	if err != nil {
		t.Fatalf("Failed to decode: %v", err)
	}
	if !bytes.Equal(raw, decoded) {
		t.Error("Invalid UTF-8 not preserved")
	}
}

func TestDecodePageRandomBytes(t *testing.T) {
	// Test with random bytes including invalid UTF-8
	raw := make([]byte, 10000)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("Failed to generate random bytes: %v", err)
	}

	encoded := EncodePage(raw)
	decoded, err := DecodePage(encoded)
	if err != nil {
		t.Fatalf("Failed to decode random bytes: %v", err)
	}
	if !bytes.Equal(raw, decoded) {
		t.Error("Random bytes round-trip failed")
	}
}

func TestEventKindsConstant(t *testing.T) {
	// All event kinds from design should be present - literal design strings
	expectedKinds := []string{
		"run_opened",
		"probe_started",
		"probe_finished",
		"engine_started",
		"engine_stopping",
		"turn_submitted",
		"turn_state",
		"participant_state",
		"attempt_begun",
		"attempt_completed",
		"attempt_unknown",
		"attempt_wait",
		"cooldown",
		"cooldown_cleared",
		"member_health",
		"health_check",
		"reviewer_excused",
		"message_appended",
		"candidate_frozen",
		"verdict_recorded",
		"verdicts_delivered",
		"block_opened",
		"block_state",
		"capacity",
		"deadline",
		"budget",
		"budget_estimate_exceeded",
		"budget_exhausted",
		"override",
		"conversation_created",
		"conversation_sandbox_changed",
		"tool_call_accepted",
		"tool_result",
		"observation",
		"staged",
		"unstaged",
		"web_referee_decision",
		"referee_decision",
		"verdict_evidence",
		"change_set_frozen",
		"apply_started",
		"apply_file",
		"apply_finished",
		"apply_recovered",
		"change_set_discarded",
		"referee_read",
		"exec_call",
		"exec_result",
		"exec_abandoned",
		"exec_containment_unverified",
		"mcp_call", "mcp_result", "mcp_error", "mcp_abandoned", "tool_call_resolved",
		"effect_set_created", "effect_skipped", "effect_dispatch", "effect_outcome",
		"effect_acknowledged", "effect_set_discarded",
		"proposals_dispatched",
		"proposals_complete",
		"critiques_dispatched",
		"critiques_complete",
		"integration_dispatched",
		"author_tools",
	}

	// Check exact set match
	if len(EventKinds) != len(expectedKinds) {
		t.Errorf("EventKinds length mismatch: got %d, expected %d", len(EventKinds), len(expectedKinds))
	}

	for _, kind := range expectedKinds {
		found := false
		for _, k := range EventKinds {
			if k == kind {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("EventKinds missing design string: %s", kind)
		}
	}

	for _, k := range EventKinds {
		found := false
		for _, kind := range expectedKinds {
			if k == kind {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("EventKinds contains unexpected value: %s", k)
		}
	}
}

func TestRequestNames(t *testing.T) {
	// All request types should have string constants
	requests := []string{
		RequestHello,
		RequestStatus,
		RequestSubmit,
		RequestCancel,
		RequestOverride,
		RequestRelease,
		RequestTurn,
		RequestTranscript,
		RequestContent,
		RequestSubscribe,
		RequestUnsubscribe,
		RequestConversations,
		RequestConversation,
	}

	expectedNames := map[string]bool{
		"hello":         true,
		"status":        true,
		"submit":        true,
		"cancel":        true,
		"override":      true,
		"release":       true,
		"turn":          true,
		"transcript":    true,
		"content":       true,
		"subscribe":     true,
		"unsubscribe":   true,
		"conversations": true,
		"conversation":  true,
	}

	for _, r := range requests {
		if !expectedNames[r] {
			t.Errorf("Unexpected request type: %s", r)
		}
	}

	// Check that all expected names are present
	if len(requests) != len(expectedNames) {
		t.Errorf("Request names length mismatch: got %d, expected %d", len(requests), len(expectedNames))
	}
}

func TestErrorCodes(t *testing.T) {
	// All error codes from design - literal design strings
	expectedCodes := []string{
		"protocol",
		"stopping",
		"busy",
		"orphaned_holds",
		"quick_profile_unknown",
		"preset_invalid",
		"unprobed",
		"policy",
		"budget",
		"provisional",
		"not_incomplete",
		"reason_required",
		"no_hold",
		"ambiguous",
		"no_such_hold",
		"frame",
		"lagging",
		"submission_conflict",
		"internal",
		"not_open",
		"not_found",
		"bad_request",
		"probing",
		"workspace_mismatch",
		"max_rounds",
		"egress",
		"base_changed",
		"workspace_missing",
		"not_appliable",
	}

	errorCodes := []string{
		ErrorCodeProtocol,
		ErrorCodeStopping,
		ErrorCodeBusy,
		ErrorCodeOrphanedHolds,
		ErrorCodeQuickProfileUnknown,
		ErrorCodePresetInvalid,
		ErrorCodeUnprobed,
		ErrorCodePolicy,
		ErrorCodeBudget,
		ErrorCodeProvisional,
		ErrorCodeNotIncomplete,
		ErrorCodeReasonRequired,
		ErrorCodeNoHold,
		ErrorCodeAmbiguous,
		ErrorCodeNoSuchHold,
		ErrorCodeFrame,
		ErrorCodeLagging,
		ErrorCodeSubmissionConflict,
		ErrorCodeInternal,
		ErrorCodeNotOpen,
		ErrorCodeNotFound,
		ErrorCodeBadRequest,
		ErrorCodeProbing,
		ErrorCodeWorkspaceMismatch,
		ErrorCodeMaxRounds,
		ErrorCodeEgress,
		ErrorCodeBaseChanged,
		ErrorCodeWorkspaceMissing,
		ErrorCodeNotAppliable,
	}

	// Check lengths match
	if len(errorCodes) != len(expectedCodes) {
		t.Errorf("Error codes count mismatch: got %d, expected %d", len(errorCodes), len(expectedCodes))
	}

	// Check all expected codes are present
	for _, code := range expectedCodes {
		found := false
		for _, c := range errorCodes {
			if c == code {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Error code missing from constants: %s", code)
		}
	}

	// Check no unexpected codes are present
	for _, c := range errorCodes {
		found := false
		for _, code := range expectedCodes {
			if c == code {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Unexpected error code constant: %s", c)
		}
	}
}

func TestSubmitReplyJSON(t *testing.T) {
	qp := "fast"
	reply := SubmitReply{
		TurnID:          "turn-123",
		Preset:          "review",
		QuickProfile:    &qp,
		EstimatedTokens: 50000,
		ConversationID:  "conv-456",
		ContextHash:     "ctx-abc123",
	}

	data, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	expectedKeys := map[string]bool{
		"turn_id":                     true,
		"preset":                      true,
		"quick_profile":               true,
		"estimated_tokens":            true,
		"worst_case_estimated_tokens": true,
		"conversation_id":             true,
		"context_hash":                true,
	}

	// Check exact key set
	if len(m) != len(expectedKeys) {
		t.Errorf("SubmitReply has %d keys, expected %d. Keys: %v", len(m), len(expectedKeys), m)
	}
	for key := range m {
		if !expectedKeys[key] {
			t.Errorf("Unexpected key in SubmitReply: %s", key)
		}
	}
}

func TestSubmitRequestWithoutPreset(t *testing.T) {
	// Test that SubmitRequest without preset marshals without the preset field
	// but includes the required workspace field
	req := SubmitRequest{
		SubmissionID: "sub-123",
		Input:        "test input",
		Workspace:    "/home/user",
		// Preset is nil
	}

	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	if _, ok := m["preset"]; ok {
		t.Error("Nil preset should be omitted from JSON")
	}

	// Also verify the present fields
	expectedKeys := map[string]bool{
		"submission_id": true,
		"input":         true,
		"workspace":     true,
	}

	if len(m) != len(expectedKeys) {
		t.Errorf("SubmitRequest has %d keys, expected %d. Keys: %v", len(m), len(expectedKeys), m)
	}
	for key := range m {
		if !expectedKeys[key] {
			t.Errorf("Unexpected key in SubmitRequest: %s", key)
		}
	}
}

func TestStatusReplyJSON(t *testing.T) {
	reply := StatusReply{
		RunID:         "run-123",
		DefaultPreset: "review",
		Revision:      Revision{Default: 2, Ceiling: 5},
	}

	data, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	expectedKeys := map[string]bool{
		"run_id":                true,
		"run_started_at":        true,
		"roster_path":           true,
		"roster_hash":           true,
		"roster_file_changed":   true,
		"default_preset":        true,
		"presets":               true,
		"deadlines_provisional": true,
		"participants":          true,
		"pools":                 true,
		"orphaned_holds":        true,
		"quick_profiles":        true,
		"turns_open":            true,
		"engine_started_at":     true,
		"revision":              true,
	}

	// Check exact key set
	if len(m) != len(expectedKeys) {
		t.Errorf("StatusReply has %d keys, expected %d. Keys: %v", len(m), len(expectedKeys), m)
	}
	for key := range m {
		if !expectedKeys[key] {
			t.Errorf("Unexpected key in StatusReply: %s", key)
		}
	}
}

func TestHelloReplyJSON(t *testing.T) {
	reply := HelloReply{
		EngineVersion: "1.0.0",
		Protocol:      1,
		RunID:         "run-123",
		RunFirstSeq:   100,
		RosterHash:    "abc123",
		ManifestHash:  ptrString("def456"),
		State:         "started",
	}

	data, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	expectedKeys := map[string]bool{
		"engine_version":     true,
		"protocol":           true,
		"run_id":             true,
		"run_first_seq":      true,
		"roster_hash":        true,
		"manifest_hash":      true,
		"roster_file_sha256": true,
		"state":              true,
	}

	// Check exact key set
	if len(m) != len(expectedKeys) {
		t.Errorf("HelloReply has %d keys, expected %d. Keys: %v", len(m), len(expectedKeys), m)
	}
	for key := range m {
		if !expectedKeys[key] {
			t.Errorf("Unexpected key in HelloReply: %s", key)
		}
	}
}

func TestHelloReplyNullManifestHashRoundTrip(t *testing.T) {
	// Test typed roundtrip of HelloReply with null manifest_hash (probing state)
	reply := HelloReply{
		EngineVersion: "1.0.0",
		Protocol:      1,
		RunID:         "run-123",
		RunFirstSeq:   100,
		RosterHash:    "abc123",
		ManifestHash:  nil, // null during probing
		State:         "probing",
	}

	f, err := NewReply("hello-id", reply)
	if err != nil {
		t.Fatalf("NewReply failed: %v", err)
	}

	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.Write(f); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	r := NewReader(&buf)
	f2, err := r.Read()
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}

	var reply2 HelloReply
	if err := json.Unmarshal(f2.Body, &reply2); err != nil {
		t.Fatalf("Unmarshal failed: %v", err)
	}

	if reply2.ManifestHash != nil {
		t.Errorf("ManifestHash should be null, got %v", reply2.ManifestHash)
	}
	if reply2.State != "probing" {
		t.Errorf("State mismatch: expected probing, got %s", reply2.State)
	}
	if reply2.RunFirstSeq != 100 {
		t.Errorf("RunFirstSeq mismatch: expected 100, got %d", reply2.RunFirstSeq)
	}
}

func TestEvEngineStartedJSON(t *testing.T) {
	ev := EvEngineStarted{
		RunID:             "run-123",
		ManifestHash:      "abc123",
		RosterHash:        "def456",
		RecoveredAttempts: 5,
		UncertainCapacity: []string{"pool1", "pool2"},
		OrphanedHolds:     []Hold{},
		Unprobed:          []string{"participant1"},
	}

	data, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	expectedKeys := map[string]bool{
		"run_id":             true,
		"manifest_hash":      true,
		"roster_hash":        true,
		"recovered_attempts": true,
		"uncertain_capacity": true,
		"orphaned_holds":     true,
		"unprobed":           true,
	}

	// Check exact key set
	if len(m) != len(expectedKeys) {
		t.Errorf("EvEngineStarted has %d keys, expected %d. Keys: %v", len(m), len(expectedKeys), m)
	}
	for key := range m {
		if !expectedKeys[key] {
			t.Errorf("Unexpected key in EvEngineStarted: %s", key)
		}
	}
}

func TestSetObserver(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)

	var encodedLength int
	w.SetObserver(func(len int) {
		encodedLength = len
	})

	f := Frame{
		ID:   "test",
		Type: "submit",
	}

	if err := w.Write(f); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	if encodedLength == 0 {
		t.Error("Observer was not called")
	}

	if encodedLength != buf.Len() {
		t.Errorf("Observer received wrong length: %d vs %d", encodedLength, buf.Len())
	}
}

func TestNewRequest(t *testing.T) {
	req := SubmitRequest{
		SubmissionID: "sub-123",
		Input:        "test input",
	}

	f, err := NewRequest("id-1", RequestSubmit, req)
	if err != nil {
		t.Fatalf("NewRequest failed: %v", err)
	}

	if f.ID != "id-1" || f.Type != RequestSubmit {
		t.Errorf("Request frame incorrect: %+v", f)
	}

	var decoded SubmitRequest
	if err := json.Unmarshal(f.Body, &decoded); err != nil {
		t.Fatalf("Failed to unmarshal request body: %v", err)
	}
	if decoded.SubmissionID != "sub-123" {
		t.Error("Request body not encoded correctly")
	}
}

func TestNewReply(t *testing.T) {
	reply := SubmitReply{
		TurnID: "turn-123",
		Preset: "review",
	}

	f, err := NewReply("id-1", reply)
	if err != nil {
		t.Fatalf("NewReply failed: %v", err)
	}

	if f.ID != "id-1" || f.Type != "reply" {
		t.Errorf("Reply frame incorrect: %+v", f)
	}

	// Verify body unmarshals correctly
	var decoded SubmitReply
	if err := json.Unmarshal(f.Body, &decoded); err != nil {
		t.Fatalf("Failed to unmarshal reply body: %v", err)
	}
	if decoded.TurnID != "turn-123" || decoded.Preset != "review" {
		t.Error("Reply body not decoded correctly")
	}
}

func TestNewError(t *testing.T) {
	detail := "another turn is open"
	err := &Error{
		Code:   ErrorCodeBusy,
		Detail: &detail,
	}

	f, ferr := NewError("id-1", err)
	if ferr != nil {
		t.Fatalf("NewError failed: %v", ferr)
	}

	if f.ID != "id-1" || f.Type != "error" {
		t.Errorf("Error frame incorrect: %+v", f)
	}

	var decoded Error
	if err := json.Unmarshal(f.Body, &decoded); err != nil {
		t.Fatalf("Failed to unmarshal error body: %v", err)
	}
	if decoded.Code != ErrorCodeBusy {
		t.Error("Error not encoded correctly")
	}
}

func TestNewEvent(t *testing.T) {
	body, err := json.Marshal(EvEngineStarted{RunID: "run-123"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()

	f := NewEvent(100, EventKindEngineStarted, now, body)

	if f.Type != "event" || f.Seq != 100 || f.Kind != EventKindEngineStarted {
		t.Errorf("Event frame incorrect: %+v", f)
	}

	if f.At != now.Format(time.RFC3339) {
		t.Errorf("Event timestamp incorrect: %s vs %s", f.At, now.Format(time.RFC3339))
	}
}

func TestConcurrentWrite(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)

	done := make(chan bool, 10)
	for i := 0; i < 10; i++ {
		go func(id int) {
			f := Frame{
				ID:   "id-" + strconv.Itoa(id),
				Type: "test",
			}
			if err := w.Write(f); err != nil {
				t.Errorf("Write failed: %v", err)
			}
			done <- true
		}(i)
	}

	for i := 0; i < 10; i++ {
		<-done
	}

	// Count lines in buffer
	lines := bytes.Split(buf.Bytes(), []byte{'\n'})
	count := 0
	for _, line := range lines {
		if len(line) > 0 {
			count++
		}
	}

	if count != 10 {
		t.Errorf("Expected 10 lines, got %d", count)
	}
}

func TestErrorInterface(t *testing.T) {
	err := &Error{Code: ErrorCodeBusy}
	if err.Error() != ErrorCodeBusy {
		t.Error("Error() should return code")
	}
}

func TestFrameOmitEmpty(t *testing.T) {
	// Test that omitempty fields are properly omitted
	f := Frame{
		V:    ProtocolVersion,
		Type: "test",
		ID:   "",  // should be omitted
		Seq:  0,   // should be omitted
		Kind: "",  // should be omitted
		At:   "",  // should be omitted
		Body: nil, // should be omitted
	}

	data, err := json.Marshal(f)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	if _, ok := m["id"]; ok {
		t.Error("Empty id should be omitted")
	}
	if _, ok := m["seq"]; ok {
		t.Error("Zero seq should be omitted")
	}
	if _, ok := m["kind"]; ok {
		t.Error("Empty kind should be omitted")
	}
	if _, ok := m["at"]; ok {
		t.Error("Empty at should be omitted")
	}
	if _, ok := m["body"]; ok {
		t.Error("Nil body should be omitted")
	}
}

func TestSubmitReplyWithConversation(t *testing.T) {
	qp := "fast"
	reply := SubmitReply{
		TurnID:          "turn-123",
		Preset:          "review",
		QuickProfile:    &qp,
		EstimatedTokens: 50000,
		ConversationID:  "conv-456",
		ContextHash:     "ctx-abc123",
	}

	data, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	expectedKeys := map[string]bool{
		"turn_id":                     true,
		"preset":                      true,
		"quick_profile":               true,
		"estimated_tokens":            true,
		"worst_case_estimated_tokens": true,
		"conversation_id":             true,
		"context_hash":                true,
	}

	if len(m) != len(expectedKeys) {
		t.Errorf("SubmitReply has %d keys, expected %d. Keys: %v", len(m), len(expectedKeys), m)
	}
	for key := range m {
		if !expectedKeys[key] {
			t.Errorf("Unexpected key in SubmitReply: %s", key)
		}
	}
}

func TestSubmitRequestWithConversation(t *testing.T) {
	req := SubmitRequest{
		SubmissionID:    "sub-123",
		Input:           "test input",
		Workspace:       "/home/user",
		ConversationID:  ptrString("conv-456"),
		ContextFromTurn: ptrString("turn-789"),
		MaxRounds:       ptrInt(2),
	}

	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	expectedKeys := map[string]bool{
		"submission_id":     true,
		"input":             true,
		"workspace":         true,
		"conversation_id":   true,
		"context_from_turn": true,
		"max_rounds":        true,
	}

	if len(m) != len(expectedKeys) {
		t.Errorf("SubmitRequest has %d keys, expected %d. Keys: %v", len(m), len(expectedKeys), m)
	}
	for key := range m {
		if !expectedKeys[key] {
			t.Errorf("Unexpected key in SubmitRequest: %s", key)
		}
	}
}

func TestConversationsReplyJSON(t *testing.T) {
	summary := ConversationSummary{
		ID:              "conv-123",
		CreatedAt:       "2026-11-21T10:00:00Z",
		Workspace:       ptrString("/home/user"),
		LastSubmittedAt: ptrString("2026-11-21T11:00:00Z"),
		TurnCount:       3,
		Running:         false,
		Preview:         "What is 2+2?",
	}

	reply := ConversationsReply{
		Items:      []ConversationSummary{summary},
		NextCursor: ptrString("cursor-next"),
	}

	data, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	expectedKeys := map[string]bool{
		"items":       true,
		"next_cursor": true,
	}

	if len(m) != len(expectedKeys) {
		t.Errorf("ConversationsReply has %d keys, expected %d. Keys: %v", len(m), len(expectedKeys), m)
	}
	for key := range m {
		if !expectedKeys[key] {
			t.Errorf("Unexpected key in ConversationsReply: %s", key)
		}
	}
}

func TestConversationReplyJSON(t *testing.T) {
	reply := ConversationReply{
		ID: "conv-123",
		Turns: []ConversationTurnSummary{
			{ID: "turn-1", State: "approved"},
			{ID: "turn-2", State: "incomplete"},
		},
	}

	data, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	expectedKeys := map[string]bool{
		"id":    true,
		"turns": true,
	}

	if len(m) != len(expectedKeys) {
		t.Errorf("ConversationReply has %d keys, expected %d. Keys: %v", len(m), len(expectedKeys), m)
	}
	for key := range m {
		if !expectedKeys[key] {
			t.Errorf("Unexpected key in ConversationReply: %s", key)
		}
	}
}

func TestEvConversationCreatedJSON(t *testing.T) {
	ev := EvConversationCreated{
		ConversationID: "conv-123",
	}

	data, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	expectedKeys := map[string]bool{
		"conversation_id": true,
	}

	if len(m) != len(expectedKeys) {
		t.Errorf("EvConversationCreated has %d keys, expected %d. Keys: %v", len(m), len(expectedKeys), m)
	}
	for key := range m {
		if !expectedKeys[key] {
			t.Errorf("Unexpected key in EvConversationCreated: %s", key)
		}
	}
}

func TestEvTurnSubmittedWithConversationJSON(t *testing.T) {
	qp := "fast"
	ev := EvTurnSubmitted{
		TurnID:          "turn-123",
		SubmissionID:    "sub-456",
		Preset:          "review",
		QuickProfile:    &qp,
		EstimatedTokens: 40000,
		ConversationID:  "conv-789",
	}

	data, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	expectedKeys := map[string]bool{
		"turn_id":          true,
		"submission_id":    true,
		"preset":           true,
		"quick_profile":    true,
		"estimated_tokens": true,
		"conversation_id":  true,
	}

	if len(m) != len(expectedKeys) {
		t.Errorf("EvTurnSubmitted has %d keys, expected %d. Keys: %v", len(m), len(expectedKeys), m)
	}
	for key := range m {
		if !expectedKeys[key] {
			t.Errorf("Unexpected key in EvTurnSubmitted: %s", key)
		}
	}
}

func TestStatusReplyWithRevisionJSON(t *testing.T) {
	revision := Revision{Default: 2, Ceiling: 5}
	reply := StatusReply{
		RunID:                "run-123",
		DefaultPreset:        "review",
		DeadlinesProvisional: false,
		Participants:         []Participant{},
		Pools:                []Pool{},
		OrphanedHolds:        []Hold{},
		QuickProfiles:        []QuickProfile{},
		TurnsOpen:            []string{},
		Revision:             revision,
	}

	data, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	if _, ok := m["revision"]; !ok {
		t.Error("Revision field should be present when set")
	}

	var revisionData map[string]interface{}
	revisionBytes, err := json.Marshal(m["revision"])
	if err != nil {
		t.Fatalf("Failed to marshal revision: %v", err)
	}
	if err := json.Unmarshal(revisionBytes, &revisionData); err != nil {
		t.Fatalf("Failed to unmarshal revision: %v", err)
	}

	expectedRevisionKeys := map[string]bool{
		"default": true,
		"ceiling": true,
	}

	if len(revisionData) != len(expectedRevisionKeys) {
		t.Errorf("Revision has %d keys, expected %d. Keys: %v", len(revisionData), len(expectedRevisionKeys), revisionData)
	}
	for key := range revisionData {
		if !expectedRevisionKeys[key] {
			t.Errorf("Unexpected key in Revision: %s", key)
		}
	}
}

func ptrInt(i int) *int {
	return &i
}

func TestSubmitReplyRoundtrip(t *testing.T) {
	// Test typed roundtrip of SubmitReply
	original := SubmitReply{
		TurnID:          "turn-123",
		Preset:          "review",
		QuickProfile:    ptrString("fast"),
		EstimatedTokens: 50000,
		ConversationID:  "conv-456",
		ContextHash:     "ctx-abc123",
	}

	// Marshal to JSON
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	// Unmarshal back to struct
	var roundtripped SubmitReply
	if err := json.Unmarshal(data, &roundtripped); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	// Verify field equality (not pointer equality)
	if roundtripped.TurnID != original.TurnID ||
		roundtripped.Preset != original.Preset ||
		(roundtripped.QuickProfile == nil || *roundtripped.QuickProfile != *original.QuickProfile) ||
		roundtripped.EstimatedTokens != original.EstimatedTokens ||
		roundtripped.ConversationID != original.ConversationID ||
		roundtripped.ContextHash != original.ContextHash {
		t.Errorf("Roundtrip failed: %+v != %+v", original, roundtripped)
	}
}

func TestSubmitRequestRoundtrip(t *testing.T) {
	// Test typed roundtrip of SubmitRequest with all fields
	original := SubmitRequest{
		SubmissionID:     "sub-123",
		Input:            "test input",
		Preset:           ptrString("review"),
		QuickProfile:     ptrString("fast"),
		AllowProvisional: ptrBool(true),
		Workspace:        "/home/user",
		ConversationID:   ptrString("conv-456"),
		ContextFromTurn:  ptrString("turn-789"),
		MaxRounds:        ptrInt(2),
	}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var roundtripped SubmitRequest
	if err := json.Unmarshal(data, &roundtripped); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	// Verify field equality (not pointer equality)
	if roundtripped.SubmissionID != original.SubmissionID ||
		roundtripped.Input != original.Input ||
		(roundtripped.Preset == nil || *roundtripped.Preset != *original.Preset) ||
		(roundtripped.QuickProfile == nil || *roundtripped.QuickProfile != *original.QuickProfile) ||
		(roundtripped.AllowProvisional == nil || *roundtripped.AllowProvisional != *original.AllowProvisional) ||
		roundtripped.Workspace != original.Workspace ||
		(roundtripped.ConversationID == nil || *roundtripped.ConversationID != *original.ConversationID) ||
		(roundtripped.ContextFromTurn == nil || *roundtripped.ContextFromTurn != *original.ContextFromTurn) ||
		(roundtripped.MaxRounds == nil || *roundtripped.MaxRounds != *original.MaxRounds) {
		t.Errorf("Roundtrip failed: %+v != %+v", original, roundtripped)
	}
}

func TestConversationSummaryWithNullWorkspace(t *testing.T) {
	// Test that ConversationSummary can be created with null workspace
	// (pre-migration conversations)
	summary := ConversationSummary{
		ID:              "conv-123",
		CreatedAt:       "2026-11-21T10:00:00Z",
		Workspace:       nil, // null workspace for pre-migration conversations
		LastSubmittedAt: ptrString("2026-11-21T11:00:00Z"),
		TurnCount:       1,
		Running:         false,
		Preview:         "first turn",
	}

	data, err := json.Marshal(summary)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal to map: %v", err)
	}

	// Verify workspace is null in JSON
	if wsVal, ok := m["workspace"]; !ok {
		t.Error("workspace key should be present (even if null)")
	} else if wsVal != nil {
		t.Errorf("workspace should be null, got %v", wsVal)
	}

	// Now roundtrip to struct
	var roundtripped ConversationSummary
	if err := json.Unmarshal(data, &roundtripped); err != nil {
		t.Fatalf("Failed to unmarshal to struct: %v", err)
	}

	if !reflect.DeepEqual(roundtripped, summary) {
		t.Errorf("Roundtrip failed: %+v != %+v", summary, roundtripped)
	}
}

func TestConversationsRequestRoundtrip(t *testing.T) {
	// Test typed roundtrip of ConversationsRequest with optional fields absent
	original := ConversationsRequest{
		Workspace: ptrString("/home/user"),
		Cursor:    ptrString("cursor-abc"),
		Limit:     ptrInt(50),
	}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var roundtripped ConversationsRequest
	if err := json.Unmarshal(data, &roundtripped); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	// Verify field equality (not pointer equality)
	if (roundtripped.Workspace == nil || *roundtripped.Workspace != *original.Workspace) ||
		(roundtripped.Cursor == nil || *roundtripped.Cursor != *original.Cursor) ||
		(roundtripped.Limit == nil || *roundtripped.Limit != *original.Limit) {
		t.Errorf("Roundtrip failed: %+v != %+v", original, roundtripped)
	}
}

func TestConversationsRequestRoundtripMinimal(t *testing.T) {
	// Test roundtrip with no optional fields
	original := ConversationsRequest{}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var roundtripped ConversationsRequest
	if err := json.Unmarshal(data, &roundtripped); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	if roundtripped != original {
		t.Errorf("Roundtrip failed: %+v != %+v", original, roundtripped)
	}
}

func TestConversationRequestRoundtrip(t *testing.T) {
	original := ConversationRequest{
		ID: "conv-123",
	}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	var roundtripped ConversationRequest
	if err := json.Unmarshal(data, &roundtripped); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}

	if roundtripped != original {
		t.Errorf("Roundtrip failed: %+v != %+v", original, roundtripped)
	}
}

func TestErrorWithCeilingAndRoute(t *testing.T) {
	// Test Error with new Ceiling field (for max_rounds error)
	ceiling := 5
	err := Error{
		Code:    ErrorCodeMaxRounds,
		Ceiling: &ceiling,
	}

	data, json_err := json.Marshal(err)
	if json_err != nil {
		t.Fatalf("Failed to marshal: %v", json_err)
	}

	var roundtripped Error
	if json_err := json.Unmarshal(data, &roundtripped); json_err != nil {
		t.Fatalf("Failed to unmarshal: %v", json_err)
	}

	if roundtripped.Code != err.Code || (roundtripped.Ceiling == nil || *roundtripped.Ceiling != ceiling) {
		t.Errorf("Roundtrip failed: %+v != %+v", err, roundtripped)
	}
}

func TestErrorWithRoute(t *testing.T) {
	// Test Error with new Route field (for egress error)
	route := "history"
	participant := "reviewer-1"
	err := Error{
		Code:        ErrorCodeEgress,
		Route:       &route,
		Participant: &participant,
	}

	data, json_err := json.Marshal(err)
	if json_err != nil {
		t.Fatalf("Failed to marshal: %v", json_err)
	}

	var roundtripped Error
	if json_err := json.Unmarshal(data, &roundtripped); json_err != nil {
		t.Fatalf("Failed to unmarshal: %v", json_err)
	}

	if roundtripped.Code != err.Code || (roundtripped.Route == nil || *roundtripped.Route != route) {
		t.Errorf("Roundtrip failed: %+v != %+v", err, roundtripped)
	}
}

func TestConversationsReplyRoundTrip(t *testing.T) {
	// Test typed roundtrip of ConversationsReply with null workspace and present cursor
	conversations := []ConversationSummary{
		{
			ID:              "conv-1",
			CreatedAt:       "2026-11-21T10:00:00Z",
			Workspace:       ptrString("/home/user1"),
			LastSubmittedAt: ptrString("2026-11-21T11:00:00Z"),
			TurnCount:       3,
			Running:         false,
			Preview:         "First conversation",
		},
		{
			ID:              "conv-2",
			CreatedAt:       "2026-11-21T09:00:00Z",
			Workspace:       nil, // null workspace for pre-migration conversations
			LastSubmittedAt: ptrString("2026-11-21T10:00:00Z"),
			TurnCount:       1,
			Running:         false,
			Preview:         "Second conversation",
		},
	}

	reply := ConversationsReply{
		Items:      conversations,
		NextCursor: ptrString("cursor-123"),
	}

	f, err := NewReply("test-id", reply)
	if err != nil {
		t.Fatalf("NewReply failed: %v", err)
	}

	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.Write(f); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	r := NewReader(&buf)
	f2, err := r.Read()
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}

	var reply2 ConversationsReply
	if err := json.Unmarshal(f2.Body, &reply2); err != nil {
		t.Fatalf("Unmarshal failed: %v", err)
	}

	if len(reply2.Items) != 2 || reply2.Items[1].Workspace != nil {
		t.Errorf("Null workspace not preserved in roundtrip")
	}
	if reply2.NextCursor == nil || *reply2.NextCursor != "cursor-123" {
		t.Errorf("NextCursor not preserved: %v", reply2.NextCursor)
	}
}

func TestConversationsReplyWithoutCursor(t *testing.T) {
	// Test ConversationsReply with no next cursor (last page)
	reply := ConversationsReply{
		Items: []ConversationSummary{
			{
				ID:              "conv-1",
				CreatedAt:       "2026-11-21T10:00:00Z",
				Workspace:       ptrString("/home/user"),
				LastSubmittedAt: ptrString("2026-11-21T11:00:00Z"),
				TurnCount:       1,
				Running:         false,
				Preview:         "Only conversation",
			},
		},
		NextCursor: nil, // absent when there are no more pages
	}

	f, err := NewReply("test-id", reply)
	if err != nil {
		t.Fatalf("NewReply failed: %v", err)
	}

	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.Write(f); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	r := NewReader(&buf)
	f2, err := r.Read()
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}

	var reply2 ConversationsReply
	if err := json.Unmarshal(f2.Body, &reply2); err != nil {
		t.Fatalf("Unmarshal failed: %v", err)
	}

	if reply2.NextCursor != nil {
		t.Errorf("NextCursor should be omitted, got %v", reply2.NextCursor)
	}
}

func TestFrameWithConversationsReplyExceedsMaxSize(t *testing.T) {
	// Test that a conversations reply exceeding MaxFrameBytes is refused with ErrFrameTooLarge
	// Build a reply large enough to exceed the frame cap
	conversations := make([]ConversationSummary, 0)

	// Each summary with a long workspace path grows the reply size
	longWorkspace := strings.Repeat("/very/long/workspace/path/", 50) // ~1500 chars per item
	for i := 0; i < 1000; i++ {
		ws := longWorkspace + fmt.Sprintf("-%d", i)
		conversations = append(conversations, ConversationSummary{
			ID:              fmt.Sprintf("conv-%d", i),
			CreatedAt:       "2026-11-21T10:00:00Z",
			Workspace:       &ws,
			LastSubmittedAt: ptrString("2026-11-21T11:00:00Z"),
			TurnCount:       999,
			Running:         false,
			Preview:         strings.Repeat("x", 500), // long preview
		})
	}

	reply := ConversationsReply{
		Items:      conversations,
		NextCursor: ptrString("cursor-" + strings.Repeat("x", 1000)),
	}

	f, err := NewReply("test-id", reply)
	if err != nil {
		t.Fatalf("NewReply failed: %v", err)
	}

	var buf bytes.Buffer
	w := NewWriter(&buf)
	err = w.Write(f)
	if err != ErrFrameTooLarge {
		t.Errorf("Expected ErrFrameTooLarge, got %v", err)
	}

	// Verify that Reader also detects oversized frames
	oversizeData := make([]byte, MaxFrameBytes+100)
	for i := range oversizeData {
		oversizeData[i] = 'x'
	}
	oversizeData[len(oversizeData)-1] = '\n'

	r := NewReader(bytes.NewReader(oversizeData))
	_, err = r.Read()
	if err != ErrFrameTooLarge {
		t.Errorf("Reader should refuse oversized frame, got %v", err)
	}
}

func TestConversationReplyRoundTrip(t *testing.T) {
	// Test typed roundtrip of ConversationReply
	reply := ConversationReply{
		ID: "conv-123",
		Turns: []ConversationTurnSummary{
			{ID: "turn-1", State: "approved"},
			{ID: "turn-2", State: "incomplete"},
			{ID: "turn-3", State: "running"},
		},
	}

	f, err := NewReply("test-id", reply)
	if err != nil {
		t.Fatalf("NewReply failed: %v", err)
	}

	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.Write(f); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	r := NewReader(&buf)
	f2, err := r.Read()
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}

	var reply2 ConversationReply
	if err := json.Unmarshal(f2.Body, &reply2); err != nil {
		t.Fatalf("Unmarshal failed: %v", err)
	}

	if reply2.ID != "conv-123" || len(reply2.Turns) != 3 {
		t.Errorf("ConversationReply roundtrip failed: %+v", reply2)
	}
	if reply2.Turns[1].State != "incomplete" {
		t.Errorf("Turn state not preserved: %s", reply2.Turns[1].State)
	}
}

func TestMaxConversationListSizeConstant(t *testing.T) {
	// Verify that MaxConversationListSize is defined and is 200
	if MaxConversationListSize != 200 {
		t.Errorf("MaxConversationListSize should be 200, got %d", MaxConversationListSize)
	}
}

func TestConversationListLimit(t *testing.T) {
	i := func(n int) *int { return &n }
	cases := []struct {
		in   *int
		want int
	}{{nil, 200}, {i(0), 200}, {i(-5), 200}, {i(1), 1}, {i(200), 200}, {i(201), 200}, {i(5000), 200}}
	for _, c := range cases {
		if got := ConversationListLimit(c.in); got != c.want {
			t.Errorf("ConversationListLimit(%v) = %d, want %d", c.in, got, c.want)
		}
	}
}

func ptrBool(b bool) *bool {
	return &b
}

// buildExactFrame returns a frame whose encoded line, including the newline,
// is exactly MaxFrameBytes long, together with that encoded line.
func buildExactFrame(t *testing.T) (Frame, []byte) {
	t.Helper()
	f := Frame{V: ProtocolVersion, ID: "x", Type: "content", Body: json.RawMessage(`""`)}
	base, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	pad := MaxFrameBytes - (len(base) + 1)
	f.Body = json.RawMessage(`"` + strings.Repeat("a", pad) + `"`)
	enc, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	enc = append(enc, '\n')
	if len(enc) != MaxFrameBytes {
		t.Fatalf("encoded length %d, want %d", len(enc), MaxFrameBytes)
	}
	return f, enc
}

// Every kind an evidence request returns is a known event kind, and the
// content ref of a hash is the ref the content request pages.
func TestEvidenceKindsAreEventKinds(t *testing.T) {
	known := map[string]bool{}
	for _, k := range EventKinds {
		known[k] = true
	}
	for _, k := range EvidenceEventKinds {
		if !known[k] {
			t.Errorf("evidence kind %q is not in EventKinds", k)
		}
	}
	if got := ContentRef("ab12"); got != "content:ab12" {
		t.Errorf("ContentRef = %q", got)
	}
}

// An evidence item carries its payload verbatim and a turn record carries the
// change set with refs, never content.
func TestEvidenceAndChangeSetJSONShape(t *testing.T) {
	item := EvidenceItem{Seq: 7, Kind: EventKindToolResult, Data: json.RawMessage(`{"sha256":"ab","byte_len":3}`)}
	b, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"seq":7,"kind":"tool_result","data":{"sha256":"ab","byte_len":3}}` {
		t.Errorf("item = %s", b)
	}
	cs := ChangeSetRecord{ID: "c", State: "appliable", Paths: []ChangeSetPathRecord{{Path: "a", Op: "create", NewSHA256: "ff", NewLen: 2, NewRef: ContentRef("ff"), Outcome: "pending"}}}
	b, err = json.Marshal(TurnReply{ChangeSet: &cs})
	if err != nil {
		t.Fatal(err)
	}
	var back TurnReply
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.ChangeSet == nil || back.ChangeSet.Paths[0].NewRef != "content:ff" || back.ChangeSet.Paths[0].BaseRef != nil {
		t.Errorf("round trip = %+v", back.ChangeSet)
	}
	if b, _ := json.Marshal(TurnReply{}); strings.Contains(string(b), "change_set") {
		t.Errorf("empty turn reply carries a change set: %s", b)
	}
}

// Command evidence kinds are returned by an evidence request.
func TestEvidenceKindsIncludeCommands(t *testing.T) {
	for _, k := range []string{EventKindRefereeRead, EventKindExecCall, EventKindExecResult, EventKindExecAbandoned, EventKindExecContainmentUnverified} {
		if !slices.Contains(EvidenceEventKinds, k) {
			t.Errorf("evidence kinds lack %q", k)
		}
	}
}

func TestNewBoundedContentInlineBound(t *testing.T) {
	small := NewBoundedContent("aa", make([]byte, MaxInlineBytes))
	if small.Ref != "" || len(small.Text) != MaxInlineBytes {
		t.Fatalf("at the bound the content is inline: %+v", small)
	}
	big := NewBoundedContent("bb", make([]byte, MaxInlineBytes+1))
	if big.Text != "" || big.Ref != ContentRef("bb") || big.ByteLen != MaxInlineBytes+1 {
		t.Fatalf("over the bound the content is a reference: %+v", big)
	}
}

func TestListedNameKeepsMissingNullAndText(t *testing.T) {
	var items []ConversationSummary
	in := `[{"id":"a"},{"id":"b","name":null},{"id":"c","name":"x\"y"}]`
	if err := json.Unmarshal([]byte(in), &items); err != nil {
		t.Fatal(err)
	}
	if items[0].Name.Listed {
		t.Fatalf("missing member read as listed: %+v", items[0].Name)
	}
	if !items[1].Name.Listed || items[1].Name.Text != nil {
		t.Fatalf("null member = %+v, want listed with no text", items[1].Name)
	}
	if !items[2].Name.Listed || items[2].Name.Text == nil || *items[2].Name.Text != `x"y` {
		t.Fatalf("text member = %+v", items[2].Name)
	}
	out, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	var back []map[string]json.RawMessage
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatal(err)
	}
	if _, ok := back[0]["name"]; ok {
		t.Fatalf("missing name was sent: %s", out)
	}
	if string(back[1]["name"]) != "null" || string(back[2]["name"]) != `"x\"y"` {
		t.Fatalf("names sent = %s", out)
	}
}

// A submit, turn reply and turn_submitted without retry_of encode as they did
// before the member existed (v23 delta, section 6, case 15).
func TestRetryOfOmittedWhenEmpty(t *testing.T) {
	for _, c := range []struct {
		name string
		v    any
		want string
	}{
		{"submit", SubmitRequest{SubmissionID: "s", Input: "q", Workspace: "w"}, `{"submission_id":"s","input":"q","workspace":"w"}`},
		{"empty-input submit", SubmitRequest{SubmissionID: "s", Input: "", Workspace: "w"}, `{"submission_id":"s","input":"","workspace":"w"}`},
		{"turn", TurnReply{State: "done", Mode: "review", Preset: "review"}, `{"state":"done","mode":"review","preset":"review","deadlines":{"attempt":0,"turn":0},"attempts":null,"scrub_count":0,"estimated_prompt_tokens":0,"verdicts":null,"open_blocks":null,"budget":{"exhausted":false}}`},
		{"turn_submitted", EvTurnSubmitted{TurnID: "t", SubmissionID: "s", Preset: "review", EstimatedTokens: 7, ConversationID: "c"}, `{"turn_id":"t","submission_id":"s","preset":"review","estimated_tokens":7,"conversation_id":"c"}`},
	} {
		b, err := json.Marshal(c.v)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != c.want {
			t.Errorf("%s = %s, want %s", c.name, b, c.want)
		}
	}
}

func TestFeatureRetryValue(t *testing.T) {
	if FeatureRetry != "retry" {
		t.Fatalf("FeatureRetry = %q", FeatureRetry)
	}
}

func TestRetrySubmitMayOmitInput(t *testing.T) {
	b, err := json.Marshal(SubmitRequest{SubmissionID: "s", Workspace: "w", RetryOf: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"submission_id":"s","workspace":"w","retry_of":"t1"}`; string(b) != want {
		t.Errorf("retry submit = %s, want %s", b, want)
	}
	b, _ = json.Marshal(SubmitRequest{SubmissionID: "s", Input: "more", Workspace: "w", RetryOf: "t1"})
	if want := `{"submission_id":"s","input":"more","workspace":"w","retry_of":"t1"}`; string(b) != want {
		t.Errorf("retry submit with input = %s, want %s", b, want)
	}
}

// marshalString encodes v and fails the test on error.
func marshalString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

// TestV24MembersAbsentEncodeAsBefore pins the bytes of each shape v24 changes
// when none of the new members is set (v24 delta section 6, line 1).
func TestV24MembersAbsentEncodeAsBefore(t *testing.T) {
	zeroTurn := marshalString(t, TurnReply{})
	for _, key := range []string{"turn_id", "conversation_id", "submission_id", "answer_ref"} {
		if strings.Contains(zeroTurn, `"`+key+`"`) {
			t.Errorf("zero TurnReply carries %s: %s", key, zeroTurn)
		}
	}

	cases := []struct {
		name string
		v    any
		want string
	}{
		{
			"submit request",
			SubmitRequest{SubmissionID: "s", Input: "hi", Workspace: "/w"},
			`{"submission_id":"s","input":"hi","workspace":"/w"}`,
		},
		{
			"conversation reply",
			ConversationReply{ID: "c", Turns: []ConversationTurnSummary{{ID: "t", State: "approved"}}},
			`{"id":"c","turns":[{"id":"t","state":"approved"}]}`,
		},
		{
			"conversations item with a turn",
			ConversationSummary{ID: "c", CreatedAt: "2026-12-01T10:00:00Z", Workspace: ptrString("/w"), LastSubmittedAt: ptrString("2026-12-01T11:00:00Z"), TurnCount: 2, Preview: "p"},
			`{"id":"c","created_at":"2026-12-01T10:00:00Z","workspace":"/w","last_submitted_at":"2026-12-01T11:00:00Z","turn_count":2,"running":false,"preview":"p"}`,
		},
		{
			"turn reply",
			TurnReply{State: "approved", Mode: "quick", Preset: "p", ScrubCount: 1, EstimatedPromptTokens: 7},
			`{"state":"approved","mode":"quick","preset":"p","deadlines":{"attempt":0,"turn":0},"attempts":null,"scrub_count":1,"estimated_prompt_tokens":7,"verdicts":null,"open_blocks":null,"budget":{"exhausted":false}}`,
		},
		{
			"budget refusal",
			Error{Code: ErrorCodeBudget, Budget: ptrString("context"), Participant: ptrString("a"), Admission: ptrInt64(10), Limit: ptrInt64(5)},
			`{"code":"budget","participant":"a","budget":"context","admission":10,"limit":5}`,
		},
	}
	for _, c := range cases {
		if got := marshalString(t, c.v); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

func ptrInt64(n int64) *int64 { return &n }

// TestTurnReplyV24MembersOmittedWhenAbsent checks the turn reply's encoding
// against a decode of itself into the type as it was before v24.
func TestTurnReplyV24MembersOmittedWhenAbsent(t *testing.T) {
	b := marshalString(t, TurnReply{State: "open"})
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(b), &m); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"turn_id", "conversation_id", "submission_id", "answer_ref"} {
		if _, ok := m[key]; ok {
			t.Errorf("TurnReply carries %s when unset", key)
		}
	}
	full := marshalString(t, TurnReply{State: "approved", TurnID: "t", ConversationID: "c", SubmissionID: "s", AnswerRef: ptrString("content:x")})
	for _, want := range []string{`"turn_id":"t"`, `"conversation_id":"c"`, `"submission_id":"s"`, `"answer_ref":"content:x"`} {
		if !strings.Contains(full, want) {
			t.Errorf("TurnReply lacks %s: %s", want, full)
		}
	}
}

// TestConversationsItemWithNoTurnEncodesNull: last_submitted_at is null for a
// conversation with no turn, and a client of the old string member reads it as
// the empty string (v24 delta section 3, amendment 1).
func TestConversationsItemWithNoTurnEncodesNull(t *testing.T) {
	b := marshalString(t, ConversationSummary{ID: "c", CreatedAt: "2026-12-01T10:00:00Z"})
	want := `{"id":"c","created_at":"2026-12-01T10:00:00Z","workspace":null,"last_submitted_at":null,"turn_count":0,"running":false,"preview":""}`
	if b != want {
		t.Fatalf("got %s\nwant %s", b, want)
	}
	var old struct {
		ID              string  `json:"id"`
		CreatedAt       string  `json:"created_at"`
		Workspace       *string `json:"workspace"`
		LastSubmittedAt string  `json:"last_submitted_at"`
		TurnCount       int     `json:"turn_count"`
		Running         bool    `json:"running"`
		Preview         string  `json:"preview"`
	}
	if err := json.Unmarshal([]byte(b), &old); err != nil {
		t.Fatalf("old client decode: %v", err)
	}
	if old.LastSubmittedAt != "" {
		t.Errorf("old client read %q, want the empty string", old.LastSubmittedAt)
	}
	var cur ConversationSummary
	if err := json.Unmarshal([]byte(b), &cur); err != nil || cur.LastSubmittedAt != nil {
		t.Errorf("current decode: %v, %v", err, cur.LastSubmittedAt)
	}
}

// TestOlderClientDecodesV24Replies: each changed reply, with every new member
// set, decodes into the type as it was before v24 (section 5).
func TestOlderClientDecodesV24Replies(t *testing.T) {
	zero := 0
	type oldTurn struct {
		State string `json:"state"`
	}
	type oldConversation struct {
		ID    string `json:"id"`
		Turns []struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"turns"`
	}
	type oldItem struct {
		ID string `json:"id"`
	}
	type oldError struct {
		Code   string  `json:"code"`
		Budget *string `json:"budget"`
		Limit  *int64  `json:"limit"`
	}
	parent := &ConversationParent{ConversationID: "p", TurnID: "pt"}
	var turn oldTurn
	if err := json.Unmarshal([]byte(marshalString(t, TurnReply{State: "approved", TurnID: "t", ConversationID: "c", SubmissionID: "s", AnswerRef: ptrString("r")})), &turn); err != nil || turn.State != "approved" {
		t.Errorf("turn: %v %+v", err, turn)
	}
	var conv oldConversation
	if err := json.Unmarshal([]byte(marshalString(t, ConversationReply{ID: "c", Turns: []ConversationTurnSummary{{ID: "t", State: "approved", SubmissionID: "s"}}, Parent: parent, Inherited: &zero})), &conv); err != nil || conv.ID != "c" || len(conv.Turns) != 1 || conv.Turns[0].ID != "t" {
		t.Errorf("conversation: %v %+v", err, conv)
	}
	var item oldItem
	if err := json.Unmarshal([]byte(marshalString(t, ConversationSummary{ID: "c", Parent: parent})), &item); err != nil || item.ID != "c" {
		t.Errorf("item: %v %+v", err, item)
	}
	var e oldError
	f := false
	if err := json.Unmarshal([]byte(marshalString(t, Error{Code: ErrorCodeBudget, Budget: ptrString("context"), Limit: ptrInt64(5), FitsWithoutHistory: &f})), &e); err != nil || e.Code != "budget" || *e.Limit != 5 {
		t.Errorf("error: %v %+v", err, e)
	}
}

func TestV24ErrorMembers(t *testing.T) {
	f := false
	b := marshalString(t, Error{Code: ErrorCodeBudget, FitsWithoutHistory: &f})
	if b != `{"code":"budget","fits_without_history":false}` {
		t.Errorf("false must still be sent: %s", b)
	}
	b = marshalString(t, Error{Code: ErrorCodeSubmissionClosed, ClosedAt: ptrString("t")})
	if b != `{"code":"submission_closed","closed_at":"t"}` {
		t.Errorf("closed_at: %s", b)
	}
	b = marshalString(t, Error{Code: ErrorCodeConfigChanged, ManifestHash: ptrString("h")})
	if b != `{"code":"configuration_changed","manifest_hash":"h"}` {
		t.Errorf("manifest_hash: %s", b)
	}
	b = marshalString(t, Error{Code: ErrorCodeCreationConflict, ConversationID: ptrString("c")})
	if b != `{"code":"creation_conflict","conversation_id":"c"}` {
		t.Errorf("conversation_id: %s", b)
	}
	for code, want := range map[string]string{ErrorCodeSubmissionClosed: "submission_closed", ErrorCodeConfigChanged: "configuration_changed", ErrorCodeCreationConflict: "creation_conflict", ErrorCodeNotForkable: "not_forkable"} {
		if code != want {
			t.Errorf("code %q, want %q", code, want)
		}
	}
}

func TestV24SubmitRequireManifestHash(t *testing.T) {
	b := marshalString(t, SubmitRequest{SubmissionID: "s", Input: "i", Workspace: "/w", RequireManifestHash: func() *string { s := "h"; return &s }()})
	if b != `{"submission_id":"s","input":"i","workspace":"/w","require_manifest_hash":"h"}` {
		t.Errorf("got %s", b)
	}
}

func TestV24RequestsAndReplies(t *testing.T) {
	if RequestSubmission != "submission" || RequestConversationCreate != "conversation_create" || RequestPreset != "preset" {
		t.Error("request names")
	}
	if FeatureSubmissions != "submissions" || FeatureForks != "forks" || FeaturePresets != "presets" {
		t.Error("feature names")
	}
	cases := []struct {
		name string
		v    any
		want string
	}{
		{"lookup", SubmissionRequest{SubmissionID: "s"}, `{"submission_id":"s"}`},
		{"close", SubmissionRequest{SubmissionID: "s", Close: true}, `{"submission_id":"s","close":true}`},
		{"unknown", SubmissionReply{SubmissionID: "s", Outcome: SubmissionUnknown}, `{"submission_id":"s","outcome":"unknown"}`},
		{"admitted", SubmissionReply{SubmissionID: "s", Outcome: SubmissionAdmitted, TurnID: "t", ConversationID: "c"}, `{"submission_id":"s","outcome":"admitted","turn_id":"t","conversation_id":"c"}`},
		{"closed", SubmissionReply{SubmissionID: "s", Outcome: SubmissionClosed, ClosedAt: "x"}, `{"submission_id":"s","outcome":"closed","closed_at":"x"}`},
		{"create root", ConversationCreateRequest{CreationID: "k"}, `{"creation_id":"k"}`},
		{"create fork", ConversationCreateRequest{CreationID: "k", FromTurn: ptrString("t"), Name: ptrString("")}, `{"creation_id":"k","from_turn":"t","name":""}`},
		{"created", ConversationCreateReply{ConversationID: "c", Created: false}, `{"conversation_id":"c","created":false}`},
		{"created child", ConversationCreateReply{ConversationID: "c", Created: true, Parent: &ConversationParent{ConversationID: "p", TurnID: "t"}}, `{"conversation_id":"c","created":true,"parent":{"conversation_id":"p","turn_id":"t"}}`},
		{"preset request", PresetRequest{Name: "n"}, `{"name":"n"}`},
		{"preset", PresetReply{Name: "n", ManifestHash: "h", Mode: "review", Author: "a", RequiredReviewers: []string{"r"}, MinReviewers: 1, Tools: []string{}, ReviewerTools: []string{}, NetworkAllow: []string{}, FileHolding: []string{}},
			`{"name":"n","manifest_hash":"h","mode":"review","author":"a","required_reviewers":["r"],"min_reviewers":1,"tools":[],"reviewer_tools":[],"allow_web_with_read":false,"network_allow":[],"file_holding":[]}`},
	}
	for _, c := range cases {
		if got := marshalString(t, c.v); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
	zero := 0
	b := marshalString(t, ConversationReply{ID: "c", Turns: []ConversationTurnSummary{}, Parent: &ConversationParent{ConversationID: "p", TurnID: "t"}, Inherited: &zero})
	if b != `{"id":"c","turns":[],"parent":{"conversation_id":"p","turn_id":"t"},"inherited":0}` {
		t.Errorf("conversation reply: %s", b)
	}
	if b := marshalString(t, ConversationTurnSummary{ID: "t", State: "open", SubmissionID: "s"}); b != `{"id":"t","state":"open","submission_id":"s"}` {
		t.Errorf("turn item: %s", b)
	}
}

func TestV24SubmitRequireManifestHashEmptyIsPresent(t *testing.T) {
	empty := ""
	if b := marshalString(t, SubmitRequest{SubmissionID: "s", Input: "i", RequireManifestHash: &empty}); !strings.Contains(b, `"require_manifest_hash":""`) {
		t.Errorf("explicit empty member dropped: %s", b)
	}
	var r SubmitRequest
	if err := json.Unmarshal([]byte(`{"submission_id":"s","input":"i","require_manifest_hash":""}`), &r); err != nil || r.RequireManifestHash == nil {
		t.Errorf("decoded %+v, %v; want the member present", r, err)
	}
}

func TestSubmitRequestSelectIsOmittedWhenFalse(t *testing.T) {
	data, err := json.Marshal(SubmitRequest{SubmissionID: "s", Input: "hi", Workspace: "/ws"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "select") {
		t.Fatalf("select is in %s", data)
	}
	data, err = json.Marshal(SubmitRequest{SubmissionID: "s", Input: "hi", Workspace: "/ws", Select: true})
	if err != nil || !strings.Contains(string(data), `"select":true`) {
		t.Fatalf("%s, %v", data, err)
	}
	var back SubmitRequest
	if err := json.Unmarshal(data, &back); err != nil || !back.Select {
		t.Fatalf("round trip = %+v, %v", back, err)
	}
}

func TestSelectedSubmitReplyHasFourMembers(t *testing.T) {
	data, err := json.Marshal(SubmitReply{TurnID: "t", State: StateSelecting, ConversationID: "c", ContextHash: "h", Preset: "ignored", EstimatedTokens: 5})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"turn_id":"t","state":"selecting","conversation_id":"c","context_hash":"h"}`
	if string(data) != want {
		t.Fatalf("reply = %s, want %s", data, want)
	}
	var back SubmitReply
	if err := json.Unmarshal(data, &back); err != nil || back.State != StateSelecting || back.TurnID != "t" || back.ConversationID != "c" || back.ContextHash != "h" {
		t.Fatalf("round trip = %+v, %v", back, err)
	}
}

func TestOrdinarySubmitReplyIsUnchangedByTheStateMember(t *testing.T) {
	data, err := json.Marshal(SubmitReply{TurnID: "t", Preset: "review", ConversationID: "c", ContextHash: "h"})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"turn_id":"t","preset":"review","estimated_tokens":0,"worst_case_estimated_tokens":0,"conversation_id":"c","context_hash":"h"}`
	if string(data) != want {
		t.Fatalf("reply = %s, want %s", data, want)
	}
	var back SubmitReply
	if err := json.Unmarshal(data, &back); err != nil || back.State != "" || back.Preset != "review" {
		t.Fatalf("round trip = %+v, %v", back, err)
	}
}

func TestModeSelectedEventAndTurnReplySelection(t *testing.T) {
	ev := EvModeSelected{TurnID: "t", ModeSelection: ModeSelection{
		Preset: "review", By: "fallback", Cause: "malformed",
		Offered:  []string{"solo", "review"},
		Excluded: []ExcludedCandidate{{Preset: "deliberate", Refusal: "budget"}},
		Fallback: "review", Context: "input", ContextSent: "input",
	}}
	data, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"turn_id":"t","preset":"review","by":"fallback","cause":"malformed","offered":["solo","review"],"excluded":[{"preset":"deliberate","refusal":"budget"}],"fallback":"review","context":"input","context_sent":"input"}`
	if string(data) != want {
		t.Fatalf("event = %s, want %s", data, want)
	}
	if EventKindModeSelected != "mode_selected" {
		t.Fatal(EventKindModeSelected)
	}
	reply, err := json.Marshal(TurnReply{Selection: &ev.ModeSelection})
	if err != nil || !strings.Contains(string(reply), `"selection":{"preset":"review"`) {
		t.Fatalf("%s, %v", reply, err)
	}
	reply, err = json.Marshal(TurnReply{})
	if err != nil || strings.Contains(string(reply), "selection") {
		t.Fatalf("%s, %v", reply, err)
	}
}

func TestSubmitRequestRequireTipEncoding(t *testing.T) {
	empty, id := "", "turn-1"
	cases := []struct {
		name string
		req  SubmitRequest
		want string
	}{
		{"nil", SubmitRequest{SubmissionID: "s", Input: "x"}, ""},
		{"empty", SubmitRequest{SubmissionID: "s", Input: "x", RequireTip: &empty}, `"require_tip":""`},
		{"id", SubmitRequest{SubmissionID: "s", Input: "x", RequireTip: &id}, `"require_tip":"turn-1"`},
		{"retry empty", SubmitRequest{SubmissionID: "s", RetryOf: "t", RequireTip: &empty}, `"require_tip":""`},
		{"retry id", SubmitRequest{SubmissionID: "s", RetryOf: "t", RequireTip: &id}, `"require_tip":"turn-1"`},
	}
	for _, c := range cases {
		b, err := json.Marshal(c.req)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := strings.Contains(string(b), "require_tip"); got != (c.want != "") {
			t.Fatalf("%s: %s", c.name, b)
		}
		if c.want != "" && !strings.Contains(string(b), c.want) {
			t.Fatalf("%s: %s lacks %s", c.name, b, c.want)
		}
	}
}

func TestSubmitRequestDecodeIgnoresRequireTip(t *testing.T) {
	for _, name := range []string{"require_tip", "Require_Tip", "REQUIRE_TIP"} {
		for _, v := range []string{`"abc"`, `7`, `null`} {
			var r SubmitRequest
			body := `{"submission_id":"s","input":"x","workspace":"w","` + name + `":` + v + `}`
			if err := json.Unmarshal([]byte(body), &r); err != nil {
				t.Fatalf("%s: %v", body, err)
			}
			if r.RequireTip != nil || r.RequireTipFault {
				t.Fatalf("%s filled the fields", body)
			}
		}
	}
}

// by_index is present for a deferred tool of the author_tools event and absent
// when false (v5 addendum 1, section 4).
func TestAuthorToolOfferedByIndexIsOmittedWhenFalse(t *testing.T) {
	direct, err := json.Marshal(AuthorToolOffered{Name: "wiki/get", ProviderName: "mcp_0_get"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(direct), `{"name":"wiki/get","provider_name":"mcp_0_get"}`; got != want {
		t.Errorf("direct tool = %s, want %s", got, want)
	}
	deferred, err := json.Marshal(AuthorToolOffered{Name: "docs/search", ByIndex: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(deferred), `{"name":"docs/search","by_index":true}`; got != want {
		t.Errorf("deferred tool = %s, want %s", got, want)
	}
}

func TestEventFrameTurnIDAndLegacyOmittedWhenZero(t *testing.T) {
	f := NewEvent(1, EventKindEngineStarted, time.Now(), json.RawMessage(`{}`))
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "turn_id") || strings.Contains(string(raw), "legacy") {
		t.Fatalf("zero members present: %s", raw)
	}
	f.TurnID, f.Legacy = "t1", true
	raw, _ = json.Marshal(f)
	if !strings.Contains(string(raw), `"turn_id":"t1"`) || !strings.Contains(string(raw), `"legacy":true`) {
		t.Fatalf("members missing: %s", raw)
	}
}
