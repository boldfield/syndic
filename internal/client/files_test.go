package client

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
)

func filesServerReplying(t *testing.T, pages func(n int, req wire.FilesRequest) wire.FilesReply) (*Client, *int) {
	t.Helper()
	calls := 0
	server := startTestServer(t, helloThen(func(frame wire.Frame, w *wire.Writer) bool {
		if frame.Type != wire.RequestFiles {
			return true
		}
		var req wire.FilesRequest
		if err := json.Unmarshal(frame.Body, &req); err != nil {
			t.Error(err)
			return true
		}
		reply := pages(calls, req)
		calls++
		f, _ := wire.NewReply(frame.ID, reply)
		_ = w.Write(f)
		return true
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, server.addr, "test-client", "1.0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, &calls
}

func ctx5(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestAllFilesPagesToTheEnd(t *testing.T) {
	cur := func(s string) *string { return &s }
	var seenCursors []string
	c, calls := filesServerReplying(t, func(n int, req wire.FilesRequest) wire.FilesReply {
		if req.Limit == nil || *req.Limit != 5 || req.Query != "q" || req.Workspace != "/w" {
			t.Errorf("request = %+v", req)
		}
		if req.Cursor != nil {
			seenCursors = append(seenCursors, *req.Cursor)
		}
		switch n {
		case 0:
			return wire.FilesReply{Entries: []wire.FileEntry{{Path: "a", Size: 1}}, NextCursor: cur("c1")}
		default:
			return wire.FilesReply{Entries: []wire.FileEntry{{Path: "b", Size: 2}}, Truncated: true}
		}
	})
	got, truncated, err := c.AllFilesPaged(ctx5(t), "/w", "q", 5)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got) != "[{a 1} {b 2}]" || !truncated || *calls != 2 || fmt.Sprint(seenCursors) != "[c1]" {
		t.Fatalf("got %v truncated=%v calls=%d cursors=%v", got, truncated, *calls, seenCursors)
	}
}

func TestAllFilesRefusesARepeatedCursor(t *testing.T) {
	loop := "same"
	c, calls := filesServerReplying(t, func(n int, req wire.FilesRequest) wire.FilesReply {
		return wire.FilesReply{Entries: []wire.FileEntry{{Path: "a"}}, NextCursor: &loop}
	})
	_, _, err := c.AllFiles(ctx5(t), "/w", "")
	if err == nil || !strings.Contains(err.Error(), "repeated") {
		t.Fatalf("err = %v", err)
	}
	if *calls != 2 {
		t.Fatalf("calls = %d, want 2", *calls)
	}
}

func TestAllFilesPagedRefusesBadLimitsBeforeSending(t *testing.T) {
	c, calls := filesServerReplying(t, func(int, wire.FilesRequest) wire.FilesReply { return wire.FilesReply{} })
	for _, limit := range []int{0, -1, 201} {
		if _, _, err := c.AllFilesPaged(ctx5(t), "/w", "", limit); err == nil {
			t.Errorf("limit %d accepted", limit)
		}
	}
	if *calls != 0 {
		t.Fatalf("calls = %d, want 0", *calls)
	}
	if _, _, err := c.AllFilesPaged(ctx5(t), "/w", "", 200); err != nil {
		t.Fatalf("limit 200: %v", err)
	}
}

func TestAllFilesRefusesAnOverfullPage(t *testing.T) {
	c, _ := filesServerReplying(t, func(int, wire.FilesRequest) wire.FilesReply {
		return wire.FilesReply{Entries: []wire.FileEntry{{Path: "a"}, {Path: "b"}}}
	})
	if _, _, err := c.AllFilesPaged(ctx5(t), "/w", "", 1); err == nil {
		t.Fatal("a page over the limit was accepted")
	}
}
