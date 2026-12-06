package config

import (
	"fmt"
	"net/url"
	"strings"
)

// BadGatewayUncertain is the default bad_gateway value: a 502 is an
// uncertain outcome.
const BadGatewayUncertain = "uncertain"

// DerivedIdentity names what an endpoint reaches and with which credential:
// origin:<scheme>://<host>[:<port>]|cred:<credential reference name>. The host
// is lower case and a default port is left out. It carries the credential's
// reference name, never its value (v10 delta, section 3).
func DerivedIdentity(ep EndpointProfile) string {
	scheme, host, port := "", "", ""
	if u, err := url.Parse(ep.BaseURL); err == nil {
		scheme = strings.ToLower(u.Scheme)
		host = strings.ToLower(u.Hostname())
		port = u.Port()
	}
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	origin := scheme + "://" + host
	if port != "" {
		origin += ":" + port
	}
	cred := ""
	if ep.Auth != nil {
		cred = ep.Auth.Name
	}
	return "origin:" + origin + "|cred:" + cred
}

// ScopeKey is name:<rate_limit_scope> when the endpoint sets one, and its
// derived identity otherwise.
func ScopeKey(ep EndpointProfile) string {
	if ep.RateLimitScope != nil {
		return "name:" + *ep.RateLimitScope
	}
	return DerivedIdentity(ep)
}

// validateScopes checks the scope settings of v10 delta section 8: a set
// rate_limit_scope is non-empty, bad_gateway is one of its two values, and
// endpoints sharing a scope key agree on rate_limit_per_model.
func (r *Roster) validateScopes() []error {
	var errs []error
	first := map[string]EndpointProfile{}
	for _, ep := range r.Endpoints {
		if ep.RateLimitScope != nil && strings.TrimSpace(*ep.RateLimitScope) == "" {
			errs = append(errs, fmt.Errorf("endpoint %q rate_limit_scope must be a non-empty name", ep.Name))
		}
		switch ep.BadGateway {
		case "", BadGatewayUncertain, BadGatewayServerFault:
		default:
			errs = append(errs, fmt.Errorf("endpoint %q bad_gateway must be %q or %q", ep.Name, BadGatewayUncertain, BadGatewayServerFault))
		}
		key := ScopeKey(ep)
		if prev, ok := first[key]; ok {
			if prev.RateLimitPerModel != ep.RateLimitPerModel {
				errs = append(errs, fmt.Errorf("endpoints %q and %q share rate-limit scope %q but disagree on rate_limit_per_model", prev.Name, ep.Name, key))
			}
			continue
		}
		first[key] = ep
	}
	return errs
}
