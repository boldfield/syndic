package client

// The stored login of a remote server, for the listing and for a call (v9
// delta, section 7, "Use and refresh").

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp/auth"
	"github.com/boldfield/syndic/internal/secretstore"
)

// LoginTokens returns the function that gives the token source of a remote
// server's stored login, under the same address settings login used, or nil
// when no login is stored for the server's URL. A nil store gives nil for
// every server. onToken, when set, receives every token and client secret a
// source loads or receives, for the scrub list.
func LoginTokens(store *secretstore.Store, onToken func(values ...string)) func(ctx context.Context, name string, cfg config.MCPServer) (*auth.TokenSource, error) {
	return func(_ context.Context, name string, cfg config.MCPServer) (*auth.TokenSource, error) {
		if store == nil || cfg.Transport != "http" || cfg.Auth != nil {
			return nil, nil
		}
		ref, found, err := auth.FindLogin(store, cfg.URL)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if !found {
			return nil, nil
		}
		d, err := auth.NewDiscoverer(auth.Config{URL: cfg.URL, AddressAllow: cfg.AddressAllow, AuthOrigins: cfg.AuthOrigins})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		ts := auth.NewTokenSource(d, store, ref)
		ts.OnToken = onToken
		return ts, nil
	}
}

// OpenLoginStore opens the secret store in dir, where `syndic mcp login`
// writes, for reading the logins it holds. It returns nil, and creates
// nothing, when no store file exists there: no login has been stored.
func OpenLoginStore(dir string) (*secretstore.Store, error) {
	if _, err := os.Stat(filepath.Join(dir, secretstore.FileName)); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	store, err := secretstore.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("secret store: %w", err)
	}
	return store, nil
}
