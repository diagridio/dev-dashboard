//go:build unit

package addrmap

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolveByServiceAliasAndName(t *testing.T) {
	tb := NewTable([]Container{{ID: "r1", Name: "proj-redis-1", Group: "p", Service: "redis", Aliases: []string{"cache"}, Ports: map[int]int{6379: 55001}}})
	for _, h := range []string{"redis", "cache", "proj-redis-1"} {
		got, err := tb.Resolve("p", h+":6379")
		require.NoError(t, err)
		require.Equal(t, "localhost:55001", got)
	}
}

func TestResolveFollowsContainerNetworkMode(t *testing.T) {
	app := Container{ID: "appid123", Name: "p-app-1", Group: "p", Service: "app", Ports: map[int]int{3500: 55002}}
	daprd := Container{ID: "d1", Name: "p-daprd-1", Group: "p", Service: "daprd", NetworkMode: "container:appid123"}
	tb := NewTable([]Container{app, daprd})
	got, err := tb.Resolve("p", "daprd:3500")
	require.NoError(t, err)
	require.Equal(t, "localhost:55002", got)
	require.Equal(t, app.ID, tb.Owner(daprd).ID)

	// by container name too
	daprd2 := Container{ID: "d2", Name: "x", Group: "p", Service: "d2", NetworkMode: "container:p-app-1"}
	require.Equal(t, app.ID, NewTable([]Container{app, daprd2}).Owner(daprd2).ID)
}

func TestResolveUnpublishedPort(t *testing.T) {
	tb := NewTable([]Container{{ID: "d1", Name: "daprd", Group: "p", Service: "daprd"}})
	_, err := tb.Resolve("p", "daprd:3500")
	var ue *UnpublishedError
	require.True(t, errors.As(err, &ue))
	require.Equal(t, "port 3500 of daprd isn't published", err.Error())
}

func TestResolveScopesByGroup(t *testing.T) {
	tb := NewTable([]Container{
		{ID: "1", Name: "a-redis", Group: "a", Service: "redis", Ports: map[int]int{6379: 1111}},
		{ID: "2", Name: "b-redis", Group: "b", Service: "redis", Ports: map[int]int{6379: 2222}},
	})
	a, _ := tb.Resolve("a", "redis:6379")
	b, _ := tb.Resolve("b", "redis:6379")
	require.Equal(t, "localhost:1111", a)
	require.Equal(t, "localhost:2222", b)
}

func TestResolveUnknownHostPassesThrough(t *testing.T) {
	tb := NewTable([]Container{{ID: "1", Name: "r", Group: "p", Service: "redis", Ports: map[int]int{6379: 1}}})
	for _, a := range []string{"myredis.example.com:6379", "localhost:6379", "127.0.0.1:6379", "host.docker.internal:6379"} {
		got, err := tb.Resolve("p", a)
		require.NoError(t, err)
		require.Equal(t, a, got)
	}
}

func TestNilTablePassesThrough(t *testing.T) {
	got, err := (*Table)(nil).Resolve("p", "redis:6379")
	require.NoError(t, err)
	require.Equal(t, "redis:6379", got)
}
