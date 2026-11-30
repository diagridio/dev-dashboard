//go:build unit

package state

import (
	"testing"

	"github.com/stretchr/testify/require"
)

const form2 = `{"header":{"magic":209,"formatVersion":1,"formKind":2,"serializerId":"dapr-json","serializerVersion":1},"value":{"count":3}}`
const form1 = `{"header":{"magic":209,"formatVersion":1,"formKind":1,"serializerId":"dapr-json","serializerVersion":1,"discriminator":{"chainIndex":0,"shapeHash":"h1:abc"}},"value":{"count":3}}`

func TestUnwrapEnvelope(t *testing.T) {
	v, env, ok := unwrapEnvelope([]byte(form2))
	require.True(t, ok)
	require.JSONEq(t, `{"count":3}`, string(v))
	require.Equal(t, 2, env.FormKind)
	_, env, ok = unwrapEnvelope([]byte(form1))
	require.True(t, ok)
	require.JSONEq(t, `{"chainIndex":0,"shapeHash":"h1:abc"}`, string(env.Discriminator))
	for _, no := range []string{`{"header":{"magic":1,"formatVersion":1},"value":1}`, `{"header":{"magic":209},"value":1}`,
		`{"header":{"magic":209,"formatVersion":1}}`, `{"count":3}`, `[1]`, `"x"`, `{"header":{"magic":209,`} {
		_, _, ok := unwrapEnvelope([]byte(no))
		require.False(t, ok, no)
	}
}

func TestUnwrapEnvelopeWrongTypedHeader(t *testing.T) {
	bad := `{"header":{"magic":209,"formatVersion":1,"formKind":"x","serializerId":"s","serializerVersion":1},"value":{"count":3}}`
	_, _, ok := unwrapEnvelope([]byte(bad))
	require.False(t, ok)
}
