package state

import (
	"strings"

	"github.com/diagridio/dev-dashboard/pkg/statestore"
)

// internalActorPrefix marks the actor types Dapr's runtime creates for
// workflows and activities.
const internalActorPrefix = "dapr.internal."

// Delimiter is the separator Dapr puts between a key's app-id prefix and its
// logical remainder. Exported so the API layer can validate a write's input
// and report the key it composed without restating the rule.
const Delimiter = statestore.KeyDelimiter

// ComposeKey builds the stored key for one app-id prefix and logical key. It
// is the inverse of classify for the two-segment case.
func ComposeKey(appID, key string) string { return appID + Delimiter + key }

// keyParts is a classified state key.
type keyParts struct {
	AppID      string
	LogicalKey string
	Kind       Kind
}

// classify splits a Dapr state key into its prefix, its logical remainder, and
// what produced it.
//
// This is a heuristic, not a parse. A Dapr key may itself contain the "||"
// delimiter, in which case an app record with two delimiters in its name is
// classified as actor state and hides behind the UI's "Show internal keys"
// toggle. The alternative — a maintained allowlist of Dapr-internal actor
// types — would rot against Dapr releases, so the misclassification is
// accepted and documented.
//
// Note also that the leading segment is only an app-id under the default
// keyPrefix. A component may set keyPrefix to none, name, or a literal, so
// treat AppID as an opaque prefix that is usually an app-id.
func classify(key string) keyParts {
	segs := strings.Split(key, statestore.KeyDelimiter)
	switch {
	case len(segs) < 2:
		return keyParts{LogicalKey: key, Kind: KindApp}
	case len(segs) == 2:
		kind := KindApp
		if isNextKey(segs[1]) {
			kind = KindActor
		}
		return keyParts{AppID: segs[0], LogicalKey: segs[1], Kind: kind}
	default:
		kind := KindActor
		if strings.HasPrefix(segs[1], internalActorPrefix) {
			kind = KindWorkflow
		}
		return keyParts{
			AppID:      segs[0],
			LogicalKey: strings.Join(segs[1:], statestore.KeyDelimiter),
			Kind:       kind,
		}
	}
}

// nextKeyPrefix starts every key written by .NET Dapr.Actors.Next. It mirrors
// actors.NextKeyPrefix, which this package cannot import (actors imports state).
const nextKeyPrefix = "actors-next:"

// isNextKey reports whether a logical key has the Actors.Next shape
// actors-next:<type>:<id>:<name>: exactly three parts after the prefix, with a
// non-empty type and id (the name may be empty).
func isNextKey(logical string) bool {
	rest, ok := strings.CutPrefix(logical, nextKeyPrefix)
	if !ok {
		return false
	}
	parts := strings.Split(rest, ":")
	return len(parts) == 3 && parts[0] != "" && parts[1] != ""
}
