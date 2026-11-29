package client

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
)

func TestFilesRequest(t *testing.T) {
	server := startTestServer(t, helloThen(func(frame wire.Frame, w *wire.Writer) bool {
		if frame.Type != wire.RequestFiles {
			return true
		}

		// Create test files response
		reply := wire.FilesReply{
			Entries: []wire.FileEntry{
				{Path: "file1.txt", Size: 100},
				{Path: "file2.txt", Size: 200},
			},
			NextCursor: nil,
			Truncated:  false,
		}
		replyBody, _ := wire.NewReply(frame.ID, reply)
		_ = w.Write(replyBody)
		return false
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := Dial(ctx, server.addr, "test-client", "1.0")
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer func() { _ = client.Close() }()

	// Test fetching files
	reply, err := client.Files(ctx, "/tmp/workspace", "file", nil, nil)
	if err != nil {
		t.Fatalf("Files failed: %v", err)
	}

	if len(reply.Entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(reply.Entries))
	}
	if reply.Entries[0].Path != "file1.txt" {
		t.Fatalf("unexpected path: %s", reply.Entries[0].Path)
	}
	if reply.Entries[0].Size != 100 {
		t.Fatalf("unexpected size: %d", reply.Entries[0].Size)
	}
}

func TestFilesMissingWorkspace(t *testing.T) {
	server := startTestServer(t, helloThen(func(frame wire.Frame, w *wire.Writer) bool {
		if frame.Type != wire.RequestFiles {
			return true
		}

		// Return bad_request error for missing workspace
		errReply, _ := wire.NewError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
		_ = w.Write(errReply)
		return false
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := Dial(ctx, server.addr, "test-client", "1.0")
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer func() { _ = client.Close() }()

	// Test with missing workspace - should get error
	_, err = client.Files(ctx, "/nonexistent", "query", nil, nil)
	if err == nil {
		t.Fatal("expected error for missing workspace")
	}
}

func TestFilesPaginationCursor(t *testing.T) {
	server := startTestServer(t, helloThen(func(frame wire.Frame, w *wire.Writer) bool {
		if frame.Type != wire.RequestFiles {
			return true
		}

		// Parse the request to check cursor
		var req wire.FilesRequest
		_ = json.Unmarshal(frame.Body, &req)

		cursor := ptrString("next-cursor")
		entries := []wire.FileEntry{
			{Path: "file1.txt", Size: 100},
		}

		// If there's already a cursor, return empty
		if req.Cursor != nil {
			cursor = nil
			entries = []wire.FileEntry{}
		}

		reply := wire.FilesReply{
			Entries:    entries,
			NextCursor: cursor,
			Truncated:  true,
		}
		replyBody, _ := wire.NewReply(frame.ID, reply)
		_ = w.Write(replyBody)
		return false
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := Dial(ctx, server.addr, "test-client", "1.0")
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer func() { _ = client.Close() }()

	// First request
	reply, err := client.Files(ctx, "/tmp/workspace", "file", nil, nil)
	if err != nil {
		t.Fatalf("Files failed: %v", err)
	}

	if reply.NextCursor == nil {
		t.Fatal("expected next_cursor")
	}
	if !reply.Truncated {
		t.Fatal("expected truncated to be true")
	}
}

func TestAllFilesPagedLimitValidation(t *testing.T) {
	server := startTestServer(t, helloThen(func(frame wire.Frame, w *wire.Writer) bool {
		return true
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := Dial(ctx, server.addr, "test-client", "1.0")
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer func() { _ = client.Close() }()

	// Test limit 0 - should be rejected
	_, err = client.AllFilesPaged(ctx, "/tmp/workspace", "", 0)
	if err == nil {
		t.Fatal("expected error for limit 0")
	}

	// Test limit > MaxFilesLimit - should be rejected
	_, err = client.AllFilesPaged(ctx, "/tmp/workspace", "", 201)
	if err == nil {
		t.Fatal("expected error for limit > 200")
	}

	// Test limit 1 - should be accepted (not make a request since server doesn't respond)
	// We expect a network error or timeout, not a validation error
	_, err = client.AllFilesPaged(ctx, "/tmp/workspace", "", 1)
	if err == nil || strings.Contains(err.Error(), "must be between") {
		t.Fatalf("unexpected error for valid limit: %v", err)
	}
}

func TestAllFilesPagedRepeatedCursorGuard(t *testing.T) {
	callCount := 0
	server := startTestServer(t, helloThen(func(frame wire.Frame, w *wire.Writer) bool {
		if frame.Type != wire.RequestFiles {
			return true
		}

		callCount++

		// First call: return one file with a cursor
		if callCount == 1 {
			cursor := ptrString("same-cursor")
			reply := wire.FilesReply{
				Entries:    []wire.FileEntry{{Path: "file1.txt", Size: 100}},
				NextCursor: cursor,
				Truncated:  false,
			}
			replyBody, _ := wire.NewReply(frame.ID, reply)
			_ = w.Write(replyBody)
			return true
		}

		// Second call: return the same cursor again (server bug/misbehavior)
		cursor := ptrString("same-cursor")
		reply := wire.FilesReply{
			Entries:    []wire.FileEntry{{Path: "file2.txt", Size: 200}},
			NextCursor: cursor,
			Truncated:  false,
		}
		replyBody, _ := wire.NewReply(frame.ID, reply)
		_ = w.Write(replyBody)
		return true
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := Dial(ctx, server.addr, "test-client", "1.0")
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer func() { _ = client.Close() }()

	// AllFilesPaged should detect and reject the repeated cursor
	_, err = client.AllFilesPaged(ctx, "/tmp/workspace", "", 100)
	if err == nil {
		t.Fatal("expected error for repeated cursor")
	}
	if !strings.Contains(err.Error(), "repeated cursor") {
		t.Errorf("expected 'repeated cursor' error, got: %v", err)
	}
}
