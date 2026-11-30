package main

// The daemon's call of an MCP tool: a remote server through the shared
// remote caller, a local one through callLocal, which is the next task's.

import (
	"context"
	"fmt"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
)

// mcpCall sends the one tools/call of req to the server its configuration
// names.
func mcpCall(ctx context.Context, remote *client.RemoteCaller, req engine.MCPCallRequest) mcp.CallReply {
	switch req.Config.Transport {
	case "http":
		return remote.Call(ctx, req.Server, req.Config, req.Revision, req.Tool, req.Args, req.Owner)
	case "stdio":
		return callLocal(ctx, req)
	}
	return noTransport(req.Server)
}

// callLocal is the call of a tool of a local server. It sends nothing yet:
// every call is a tool error for want of a transport. Local calls replace it.
func callLocal(_ context.Context, req engine.MCPCallRequest) mcp.CallReply {
	return noTransport(req.Server)
}

func noTransport(server string) mcp.CallReply {
	return mcp.CallReply{Kind: mcp.CallNotSent, Err: fmt.Errorf("%w: server %s", engine.ErrMCPNoTransport, server)}
}
