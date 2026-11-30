package state

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"
)

// FormatActorsNextEnvelope labels a record whose value is a .NET
// Dapr.Actors.Next envelope: {"header":{...},"value":...}.
const FormatActorsNextEnvelope = "actors-next-envelope"

// envelopeMagic is the header magic byte Actors.Next writes.
const envelopeMagic = 209

// Envelope is the header of an Actors.Next state envelope.
type Envelope struct {
	FormatVersion     int             `json:"formatVersion"`
	FormKind          int             `json:"formKind"`
	SerializerID      string          `json:"serializerId"`
	SerializerVersion int             `json:"serializerVersion"`
	Discriminator     json.RawMessage `json:"discriminator,omitempty"`
}

// unwrapEnvelope recognises an Actors.Next envelope. On a match it returns the
// inner value re-marshalled compactly and the parsed header. Anything else,
// including cut-off JSON, reports ok false.
func unwrapEnvelope(b []byte) (value []byte, env *Envelope, ok bool) {
	t := bytes.TrimSpace(b)
	if len(t) == 0 || t[0] != '{' || !utf8.Valid(b) {
		return nil, nil, false
	}
	// Cheap pre-check: ordinary JSON values on list pages skip the full unmarshal.
	if !bytes.Contains(t, []byte(`"magic"`)) {
		return nil, nil, false
	}
	var w struct {
		Header *struct {
			Magic             *int            `json:"magic"`
			FormatVersion     *float64        `json:"formatVersion"`
			FormKind          int             `json:"formKind"`
			SerializerID      string          `json:"serializerId"`
			SerializerVersion int             `json:"serializerVersion"`
			Discriminator     json.RawMessage `json:"discriminator"`
		} `json:"header"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(t, &w); err != nil {
		return nil, nil, false
	}
	h := w.Header
	if h == nil || h.Magic == nil || *h.Magic != envelopeMagic || h.FormatVersion == nil || len(w.Value) == 0 {
		return nil, nil, false
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, w.Value); err != nil {
		return nil, nil, false
	}
	env = &Envelope{
		FormatVersion:     int(*h.FormatVersion),
		FormKind:          h.FormKind,
		SerializerID:      h.SerializerID,
		SerializerVersion: h.SerializerVersion,
		Discriminator:     h.Discriminator,
	}
	return buf.Bytes(), env, true
}
