package git

import "strings"

// checkRemoteConfig refuses, as config_refused naming the key, an entry that git's reading of the
// remotes (remote.c handle_config) stops on. git reads every remote, branch and url entry on each
// fetch and push, whichever remote the operation names, so one it cannot read anywhere fails the
// operation:
//   - a url.<base>.insteadOf or pushInsteadOf, a branch.<name>.remote, pushRemote or merge,
//     remote.pushDefault, and a remote.<name> string or refspec key, written without a value;
//   - a branch section with an empty name;
//   - a remote.<name> boolean (mirror, skipDefaultUpdate, skipFetchAll, prune, pruneTags) that is
//     not a boolean;
//   - a remote.<name>.fetch or push that is not a refspec of its kind, under the repository's
//     object format.
//
// As git does, it passes over the entries of a remote whose name begins with "/".
func checkRemoteConfig(c *Captured) error {
	hexSize := c.objectIDHexSize()
	for _, e := range c.Entries {
		if !remoteConfigReadable(e, hexSize) {
			return &RefusedError{Code: CodeConfigRefused, Key: e.Key, File: e.Origin}
		}
	}
	return nil
}

// Object ids in hexadecimal: 40 characters under SHA-1, the default, and 64 under SHA-256.
const (
	sha1HexSize   = 40
	sha256HexSize = 64
)

// objectIDHexSize is the length of a hexadecimal object id in the repository: that of the object
// format git reports for it (rev-parse --show-object-format, read at the capture), which is the one
// the repository's own configuration file declares. git reads that file alone for the format and
// does not follow an include, so an extensions.objectformat that an included file sets is in the
// entries at local scope and is not the repository's format; the entries are not consulted. A
// format git does not know keeps git from opening the repository, so the capture has already
// failed on it, and a Captured built without a capture is read as SHA-1.
func (c *Captured) objectIDHexSize() int {
	if c.objectFormat == "sha256" {
		return sha256HexSize
	}
	return sha1HexSize
}

// remoteConfigReadable reports whether git's reading of the remotes accepts the entry, in a
// repository whose hexadecimal object ids have hexSize characters.
func remoteConfigReadable(e ConfigEntry, hexSize int) bool {
	section, _, _ := strings.Cut(e.Key, ".")
	sub, variable, three := splitKey(e.Key)
	variable = strings.ToLower(variable)
	switch strings.ToLower(section) {
	case "branch":
		switch {
		case !three:
			return true
		case sub == "":
			return false
		}
		switch variable {
		case "remote", "pushremote", "merge":
			return e.HasValue
		}
	case "url":
		if three && (variable == "insteadof" || variable == "pushinsteadof") {
			return e.HasValue
		}
	case "remote":
		if !three {
			return !strings.EqualFold(e.Key, "remote.pushdefault") || e.HasValue
		}
		if strings.HasPrefix(sub, "/") {
			return true
		}
		switch variable {
		case "mirror", "skipdefaultupdate", "skipfetchall", "prune", "prunetags":
			_, ok := parseGitBool(e)
			return ok
		case "fetch", "push":
			return e.HasValue && validRefspec(e.Value, variable == "fetch", hexSize)
		case "url", "pushurl", "receivepack", "uploadpack", "tagopt", "proxy", "proxyauthmethod",
			"vcs", "serveroption", "negotiationrestrict", "negotiationinclude", "followremotehead":
			return e.HasValue
		}
	}
	return true
}

// validRefspec reports whether git parses a refspec, of a fetch or of a push, as refspec.c
// parse_refspec does in a repository whose hexadecimal object ids have hexSize characters.
func validRefspec(spec string, fetch bool, hexSize int) bool {
	lhs, negative := spec, false
	switch {
	case strings.HasPrefix(lhs, "+"):
		lhs = lhs[1:]
	case strings.HasPrefix(lhs, "^"):
		lhs, negative = lhs[1:], true
	}
	colon := strings.LastIndex(lhs, ":")
	if !fetch && lhs == ":" {
		// ":" (or "+:") pushes the matching branches; git refuses "^:".
		return !negative
	}
	src, dst, hasDst := lhs, "", colon >= 0
	if hasDst {
		src, dst = lhs[:colon], lhs[colon+1:]
	}
	glob := hasDst && strings.Contains(dst, "*")
	if strings.Contains(src, "*") {
		if (hasDst && !glob) || (!hasDst && !negative && fetch) {
			return false
		}
		glob = true
	} else if hasDst && glob {
		return false
	}
	if src == "@" {
		src = "HEAD"
	}
	if negative {
		// A negative refspec has a source and no destination, and is not an object name: git
		// refuses a source that is exactly the hexadecimal form of one, at the length of the
		// repository's object format (64 characters under SHA-256, where 40 hexadecimal
		// characters name a ref). The rules for the other refspecs do not apply to it.
		return !hasDst && src != "" && (len(src) != hexSize || !isHex(src)) && checkRefnameFormat(src, glob)
	}
	if fetch {
		return (src == "" || checkRefnameFormat(src, glob)) && (dst == "" || checkRefnameFormat(dst, glob))
	}
	if src != "" && glob && !checkRefnameFormat(src, glob) {
		return false
	}
	switch {
	case !hasDst:
		return checkRefnameFormat(src, glob)
	case dst == "":
		return false
	}
	return checkRefnameFormat(dst, glob)
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isDigitIn(s[i], 16) {
			return false
		}
	}
	return true
}

// checkRefnameFormat applies git's check_refname_format with one-level names allowed, and with one
// "*" allowed when pattern is set: no "@" alone, no empty component, none beginning with "." or
// ending with ".lock", no "..", no "@{", no control character, space, "~", "^", ":", "?", "[" or
// "\", and no "." at the end.
func checkRefnameFormat(name string, pattern bool) bool {
	if name == "@" || strings.HasSuffix(name, ".") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
		var last byte
		for i := 0; i < len(part); i++ {
			switch ch := part[i]; {
			case ch < 0x20 || ch == 0x7f || strings.IndexByte(" ~^:?[\\", ch) >= 0:
				return false
			case ch == '.' && last == '.', ch == '{' && last == '@':
				return false
			case ch == '*':
				if !pattern {
					return false
				}
				pattern = false
			}
			last = part[i]
		}
	}
	return true
}
