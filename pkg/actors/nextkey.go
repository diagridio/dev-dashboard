package actors

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/diagridio/dev-dashboard/pkg/state"
)

// NextKeyPrefix starts every state key written by .NET Dapr.Actors.Next:
// actors-next:<type>:<id>:<name>, each part escaped like Uri.EscapeDataString.
const NextKeyPrefix = "actors-next:"

// Key schemes reported by SchemeOf.
const (
	SchemeClassic = "classic"
	SchemeNext    = "actors-next"
	SchemeMixed   = "mixed"
)

// EscapeDataString encodes s like .NET Uri.EscapeDataString: every UTF-8 byte
// except A-Z a-z 0-9 - _ . ~ becomes %XX with uppercase hex.
func EscapeDataString(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// splitNextKey parses "actors-next:<type>:<id>:<name>". It requires exactly
// three parts after the prefix, with non-empty type and id (the name may be
// empty), each valid percent-encoding, and returns the decoded parts.
func splitNextKey(logical string) (typ, id, name string, ok bool) {
	rest, found := strings.CutPrefix(logical, NextKeyPrefix)
	if !found {
		return "", "", "", false
	}
	parts := strings.Split(rest, ":")
	if len(parts) != 3 {
		return "", "", "", false
	}
	dec := make([]string, 3)
	for i, p := range parts {
		d, err := url.PathUnescape(p)
		if err != nil {
			return "", "", "", false
		}
		dec[i] = d
	}
	if dec[0] == "" || dec[1] == "" {
		return "", "", "", false
	}
	return dec[0], dec[1], dec[2], true
}

// parseActorKey dispatches by prefix: Next keys go to splitNextKey, anything
// else is the classic "type||id||key" form (key may itself contain "||").
func parseActorKey(logical string) (typ, id, name, scheme string, ok bool) {
	if strings.HasPrefix(logical, NextKeyPrefix) {
		// A key with the actors-next: prefix that fails to parse is not retried
		// as classic (deliberate).
		typ, id, name, ok = splitNextKey(logical)
		if !ok {
			return "", "", "", "", false
		}
		return typ, id, name, SchemeNext, true
	}
	parts := strings.SplitN(logical, "||", 3)
	if len(parts) != 3 {
		return "", "", "", "", false
	}
	return parts[0], parts[1], parts[2], SchemeClassic, true
}

// nextSearch returns the Next key prefix for a type, narrowed to one actor
// when actorID is given.
func nextSearch(actorType string, actorID *string) string {
	s := NextKeyPrefix + EscapeDataString(actorType) + ":"
	if actorID != nil {
		s += EscapeDataString(*actorID) + ":"
	}
	return s
}

// SchemeOf reports which key scheme(s) the items of a type (and of one actor,
// when actorID is given) use: "", classic, actors-next or mixed.
func SchemeOf(items []state.Item, actorType string, actorID *string) string {
	classic, next := false, false
	for _, it := range items {
		typ, id, _, scheme, ok := parseActorKey(it.LogicalKey)
		if !ok || typ != actorType || (actorID != nil && id != *actorID) {
			continue
		}
		if scheme == SchemeNext {
			next = true
		} else {
			classic = true
		}
	}
	switch {
	case classic && next:
		return SchemeMixed
	case next:
		return SchemeNext
	case classic:
		return SchemeClassic
	}
	return ""
}
