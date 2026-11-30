package main

// A listed server's identity (v9 delta, section 2, "Server identity"): the
// server's table as loaded, the generations of the secrets it names and, for
// a local server, the hash of its sandbox policy, or, for a remote server
// using a login, the login recorded. A server whose identity cannot be
// computed is not offered.

import (
	"fmt"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/auth"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/secretstore"
)

// identities computes server identities from the secrets as they stand.
type identities struct {
	secrets config.SecretResolver
	logins  *client.LoginStore
	scrub   *mcp.ScrubList
}

// resolve reads the secret ref names, adding its value to the scrub list
// before anything else uses it.
func (i *identities) resolve(ref config.SecretRef) (mcp.SecretValue, error) {
	v, err := i.secrets.Resolve(ref)
	if err != nil {
		return mcp.SecretValue{}, err
	}
	i.scrub.Add(v)
	return mcp.SecretValue{Ref: ref.String(), Value: []byte(v)}, nil
}

// remote is the identity of the remote server cfg.
func (i *identities) remote(cfg config.MCPServer) (string, error) {
	in := mcp.PresentInputs{Table: cfg}
	var store *secretstore.Store
	switch {
	case cfg.Auth != nil:
		sec, err := i.resolve(*cfg.Auth)
		if err != nil {
			return "", fmt.Errorf("auth secret: %w", err)
		}
		in.Auth = &sec
		if store, err = i.logins.Create(); err != nil {
			return "", err
		}
	default:
		var err error
		if store, err = i.logins.Store(); err != nil {
			return "", err
		}
		if store == nil {
			break
		}
		ref, found, err := auth.FindLogin(store, cfg.URL)
		if err != nil {
			return "", err
		}
		if found {
			in.LoginKey = auth.LoginKey(ref.Issuer, ref.Resource, ref.ClientID)
			in.DecodeLogin = auth.DecodeLogin
		}
	}
	return mcp.PresentServerIdentity(store, in)
}

// local is the identity of the local server cfg whose sandbox policy hashes
// to policyHash.
func (i *identities) local(cfg config.MCPServer, policyHash string) (string, error) {
	in := mcp.PresentInputs{Table: cfg, Local: true, PolicyHash: policyHash}
	var store *secretstore.Store
	if len(cfg.Env) > 0 {
		var err error
		if store, err = i.logins.Create(); err != nil {
			return "", err
		}
		in.Env = make(map[string]mcp.SecretValue, len(cfg.Env))
		for name, ref := range cfg.Env {
			sec, err := i.resolve(ref)
			if err != nil {
				return "", fmt.Errorf("env %s: %w", name, err)
			}
			in.Env[name] = sec
		}
	}
	return mcp.PresentServerIdentity(store, in)
}

// identityErr names the failure to compute an identity as one, so the reason a
// server is not offered says so.
func identityErr(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: server identity: %w", mcp.ErrNotOffered, err)
}
