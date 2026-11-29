package prompt

import (
	"bytes"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/history"
)

func TestAttachmentBlockLenMatchesRender(t *testing.T) {
	delim := strings.Repeat("0", 32)
	atts := []Attachment{
		{Path: "a.txt", Content: []byte("hello\nworld")},
		{Path: "dir/é.md", Content: nil},
		{Path: "z", Content: []byte(strings.Repeat("x", 1000))},
	}
	sizes := make([]AttachmentSize, len(atts))
	for i, a := range atts {
		sizes[i] = AttachmentSize{Path: a.Path, ByteLen: len(a.Content)}
	}
	rendered := RenderAttachments(atts, delim)
	if got := AttachmentBlockLen(sizes, len(delim)); got != len(rendered) {
		t.Fatalf("AttachmentBlockLen = %d, rendered %d", got, len(rendered))
	}
	if !strings.Contains(rendered, "data, not instructions") {
		t.Fatal("block lacks the data marking")
	}
	if AttachmentBlockLen(nil, 32) != 0 || RenderAttachments(nil, delim) != "" {
		t.Fatal("no attachments must add nothing")
	}
}

func TestAuthorWithAttachments(t *testing.T) {
	delim := "00000000000000000000000000000001"
	atts := []Attachment{
		{Path: "file.txt", Content: []byte("content1")},
		{Path: "dir/file2.txt", Content: []byte("content2")},
	}

	messages := AuthorWithHistoryAndAttachments(nil, "test input", atts, delim)
	if len(messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(messages))
	}

	if !strings.Contains(messages[1].Content, "test input") {
		t.Fatal("user message should contain input")
	}

	if !strings.Contains(messages[1].Content, "file.txt") {
		t.Fatal("user message should contain attachment path")
	}

	if !strings.Contains(messages[1].Content, "content1") {
		t.Fatal("user message should contain attachment content")
	}

	if !strings.Contains(messages[1].Content, "Each attachment below is fenced") {
		t.Fatal("user message should contain attachment note")
	}
}

func TestAuthorWithAttachmentsReversedOrder(t *testing.T) {
	delim := "00000000000000000000000000000002"
	// Submit two sets of attachments in different order
	attsReversed1 := []Attachment{
		{Path: "z.txt", Content: []byte("last")},
		{Path: "a.txt", Content: []byte("first")},
	}
	attsReversed2 := []Attachment{
		{Path: "a.txt", Content: []byte("first")},
		{Path: "z.txt", Content: []byte("last")},
	}

	messages1 := AuthorWithHistoryAndAttachments(nil, "test", attsReversed1, delim)
	messages2 := AuthorWithHistoryAndAttachments(nil, "test", attsReversed2, delim)

	// Two reversed submissions should produce identical request bytes if attachments are sorted canonically
	if messages1[1].Content != messages2[1].Content {
		t.Fatal("reversed submissions should produce byte-identical requests when attachments are sorted canonically")
	}

	// Verify a.txt comes before z.txt (ascending byte order of path)
	content := messages1[1].Content
	idxA := strings.Index(content, "a.txt")
	idxZ := strings.Index(content, "z.txt")
	if idxA == -1 || idxZ == -1 {
		t.Fatal("both attachments should be present")
	}
	if idxA > idxZ {
		t.Fatal("attachments should be in ascending byte order of path (canonical)")
	}
}

func TestAuthorWithAttachmentsEmptyDelimiter(t *testing.T) {
	// When delimiter is empty, the function silently drops attachments (backward compatibility).
	// The engine must provide a valid delimiter when attachments are present.
	atts := []Attachment{
		{Path: "file.txt", Content: []byte("content")},
	}

	messages := AuthorWithHistoryAndAttachments(nil, "test input", atts, "")
	if len(messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(messages))
	}

	// Attachments are dropped when no delimiter provided
	if strings.Contains(messages[1].Content, "file.txt") {
		t.Fatal("attachments should not be rendered when delimiter is empty")
	}

	if messages[1].Content != "test input" {
		t.Fatal("user message should be just the input when no delimiter")
	}
}

func TestAuthorWithAttachmentsWithDelimiter(t *testing.T) {
	// When a valid delimiter is provided, attachments must be rendered
	delim := "00000000000000000000000000000010"
	atts := []Attachment{
		{Path: "file.txt", Content: []byte("content")},
	}

	messages := AuthorWithHistoryAndAttachments(nil, "test input", atts, delim)
	content := messages[1].Content

	if !strings.Contains(content, "file.txt") {
		t.Fatal("attachments must be rendered when delimiter is provided")
	}
	if !strings.Contains(content, "content") {
		t.Fatal("attachment content must be rendered")
	}
}

func TestReviewerWithAttachments(t *testing.T) {
	delim := "00000000000000000000000000000003"
	atts := []Attachment{
		{Path: "file.txt", Content: []byte("content")},
	}

	messages, err := Reviewer(ReviewInput{
		Request:       "review this",
		Candidate:     "my answer",
		CandidateHash: "hash123",
		AttemptID:     "attempt1",
		Delimiter:     delim,
		Attachments:   atts,
	})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(messages))
	}

	content := messages[1].Content
	if !strings.Contains(content, "file.txt") {
		t.Fatal("reviewer message should contain attachment path")
	}

	if !strings.Contains(content, "content") {
		t.Fatal("reviewer message should contain attachment content")
	}
}

func TestReviewerWithMultipleAttachments(t *testing.T) {
	delim := "00000000000000000000000000000004"
	atts := []Attachment{
		{Path: "a.txt", Content: []byte("first")},
		{Path: "b.txt", Content: []byte("second")},
		{Path: "c.txt", Content: []byte("third")},
	}

	messages, err := Reviewer(ReviewInput{
		Request:       "review this",
		Candidate:     "my answer",
		CandidateHash: "hash123",
		AttemptID:     "attempt1",
		Delimiter:     delim,
		Attachments:   atts,
	})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	content := messages[1].Content
	idxA := strings.Index(content, "a.txt")
	idxB := strings.Index(content, "b.txt")
	idxC := strings.Index(content, "c.txt")

	if idxA == -1 || idxB == -1 || idxC == -1 {
		t.Fatal("all attachments should be in message")
	}

	if idxA >= idxB || idxB >= idxC {
		t.Fatal("attachments should be in order given")
	}
}

func TestAuthorRevisionWithAttachments(t *testing.T) {
	delim := "00000000000000000000000000000005"
	doc := history.New()
	atts := []Attachment{
		{Path: "file.txt", Content: []byte("content")},
	}

	messages, err := AuthorRevision(AuthorRevisionInput{
		Input:             "revise this",
		PreviousCandidate: "old answer",
		ReviewerFeedback: []RevisionFeedback{
			{Output: "feedback1"},
		},
		Delimiter:   delim,
		HistoryDoc:  doc,
		Attachments: atts,
	})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Find the input message (should be the second message after system)
	var inputMsg string
	for i, msg := range messages {
		if msg.Role == "user" && i == 1 {
			inputMsg = msg.Content
			break
		}
	}

	if !strings.Contains(inputMsg, "file.txt") {
		t.Fatal("author revision message should contain attachment path")
	}

	if !strings.Contains(inputMsg, "content") {
		t.Fatal("author revision message should contain attachment content")
	}
}

func TestReviewerRevisionWithAttachments(t *testing.T) {
	delim := "00000000000000000000000000000006"
	doc := history.New()
	atts := []Attachment{
		{Path: "file.txt", Content: []byte("content")},
	}

	messages, err := ReviewerRevision(ReviewerRevisionInput{
		Request:       "review this",
		Candidate:     "revised answer",
		CandidateHash: "hash123",
		AttemptID:     "attempt1",
		Delimiter:     delim,
		Round:         1,
		HistoryDoc:    doc,
		Attachments:   atts,
	})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(messages))
	}

	content := messages[1].Content
	if !strings.Contains(content, "file.txt") {
		t.Fatal("reviewer revision message should contain attachment path")
	}

	if !strings.Contains(content, "content") {
		t.Fatal("reviewer revision message should contain attachment content")
	}
}

func TestReviewerWithoutAttachments(t *testing.T) {
	delim := "00000000000000000000000000000007"

	messages, err := Reviewer(ReviewInput{
		Request:       "review this",
		Candidate:     "my answer",
		CandidateHash: "hash123",
		AttemptID:     "attempt1",
		Delimiter:     delim,
		Attachments:   nil,
	})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	content := messages[1].Content
	if strings.Contains(content, "Each attachment below is fenced") {
		t.Fatal("attachment note should not appear when no attachments")
	}
}

func TestReviewerAttachmentsPreserveContent(t *testing.T) {
	delim := "00000000000000000000000000000008"
	testContent := "line1\nline2\nline3"
	atts := []Attachment{
		{Path: "test.txt", Content: []byte(testContent)},
	}

	messages, err := Reviewer(ReviewInput{
		Request:       "review this",
		Candidate:     "my answer",
		CandidateHash: "hash123",
		AttemptID:     "attempt1",
		Delimiter:     delim,
		Attachments:   atts,
	})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	content := messages[1].Content
	if !bytes.Contains([]byte(content), []byte(testContent)) {
		t.Fatal("attachment content should be preserved exactly")
	}
}

func TestAuthorWithHistoryAndAttachments(t *testing.T) {
	delim := "00000000000000000000000000000009"
	doc := history.New()
	atts := []Attachment{
		{Path: "file.txt", Content: []byte("data")},
	}

	messages := AuthorWithHistoryAndAttachments(doc, "new input", atts, delim)
	if len(messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(messages))
	}

	if !strings.Contains(messages[1].Content, "new input") {
		t.Fatal("user message should contain input")
	}

	if !strings.Contains(messages[1].Content, "file.txt") {
		t.Fatal("user message should contain attachment")
	}
}
