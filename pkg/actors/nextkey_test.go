//go:build unit

package actors

import (
	"testing"

	"github.com/diagridio/dev-dashboard/pkg/state"
	"github.com/stretchr/testify/require"
)

func TestEscapeDataString(t *testing.T) {
	cases := map[string]string{
		"hold-a": "hold-a", "id with space": "id%20with%20space", "a/b": "a%2Fb",
		"a:b": "a%3Ab", "50%": "50%25", "a@b": "a%40b", "café": "caf%C3%A9", "A_b.c~d": "A_b.c~d",
	}
	for in, want := range cases {
		require.Equal(t, want, EscapeDataString(in), in)
	}
}

func TestSplitNextKey(t *testing.T) {
	typ, id, name, ok := splitNextKey("actors-next:CargoHold:hold-a:crates")
	require.True(t, ok)
	require.Equal(t, []string{"CargoHold", "hold-a", "crates"}, []string{typ, id, name})
	typ, id, name, ok = splitNextKey("actors-next:Cart:a%3Ab:x%20y")
	require.True(t, ok)
	require.Equal(t, []string{"Cart", "a:b", "x y"}, []string{typ, id, name})
	for _, bad := range []string{"actors-next:Cart:demo", "actors-next:Cart:demo:a:b", "actors-next::demo:x",
		"actors-next:Cart::x", "actors-next:Cart:%ZZ:x", "Cart||demo||x"} {
		_, _, _, ok := splitNextKey(bad)
		require.False(t, ok, bad)
	}
}

func TestParseActorKeyClassic(t *testing.T) {
	typ, id, name, scheme, ok := parseActorKey("Counter||a||count")
	require.True(t, ok)
	require.Equal(t, []string{"Counter", "a", "count", SchemeClassic}, []string{typ, id, name, scheme})
}

func TestParseActorKeyMalformedNext(t *testing.T) {
	for _, bad := range []string{"actors-next:foo", "actors-next:Cart::x", "actors-next:Cart:%ZZ:x"} {
		_, _, _, _, ok := parseActorKey(bad)
		require.False(t, ok, bad)
	}
}

func TestSchemeOfClassicOnly(t *testing.T) {
	items := []state.Item{{LogicalKey: "Counter||a||count"}}
	require.Equal(t, SchemeClassic, SchemeOf(items, "Counter", nil))
}

func TestNextSearch(t *testing.T) {
	require.Equal(t, "actors-next:Cart:", nextSearch("Cart", nil))
	id := "id with space"
	require.Equal(t, "actors-next:Cart:id%20with%20space:", nextSearch("Cart", &id))
}

func TestIDsFromStateMixed(t *testing.T) {
	items := []state.Item{
		{LogicalKey: "Cart||a||cart"}, {LogicalKey: "actors-next:Cart:a:pings"},
		{LogicalKey: "actors-next:Cart:b%20c:cart"}, {LogicalKey: "actors-next:Other:z:x"},
	}
	require.Equal(t, map[string]int{"a": 2, "b c": 1}, IDsFromState(items, "Cart"))
	require.Len(t, StateKeysFor(items, "Cart", "a"), 2)
	require.Equal(t, SchemeMixed, SchemeOf(items, "Cart", nil))
	b := "b c"
	require.Equal(t, SchemeNext, SchemeOf(items, "Cart", &b))
	require.Equal(t, "", SchemeOf(items, "Missing", nil))
}
