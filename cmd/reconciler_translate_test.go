//go:build unit

package cmd

import (
	"testing"

	"github.com/diagridio/dev-dashboard/pkg/statestore"
)

// In compose container posture the dashboard shares the compose network, so
// an in-network store address must reach the pool untouched. Host posture
// rewrites it to localhost:<published>, which would be wrong here. The guard
// is composeEnv == nil, which container posture gets by never constructing a
// ComposeSource — this test pins that behavior against a future refactor.
func TestTranslateIsNoOpWithoutComposeEnv(t *testing.T) {
	rc := &reconciler{composeEnv: nil}
	in := statestore.Component{
		Name: "statestore",
		Path: "/components/statestore.yaml",
		Metadata: map[string]string{
			"redisHost": "redis:6379",
		},
	}

	got := rc.translate(in)

	if got.Metadata["redisHost"] != "redis:6379" {
		t.Fatalf("in-network address was rewritten: got %q want %q",
			got.Metadata["redisHost"], "redis:6379")
	}
}

func redisComp(host string) statestore.Component {
	return statestore.Component{
		Name: "statestore", Type: "state.redis", Path: "/components/statestore.yaml",
		Metadata: map[string]string{"redisHost": host},
	}
}

// Under aspire container posture a host daprd's component says localhost, which
// inside the dashboard container is the container itself: the dashboard dials
// the host through host.docker.internal instead (same port).
func TestTranslateAspireContainerLoopback(t *testing.T) {
	rc := &reconciler{aspireContainer: aspireContainer(ModeAspire, true)}
	cases := map[string]string{
		"localhost:6379": "host.docker.internal:6379",
		"127.0.0.1:6380": "host.docker.internal:6380",
		"[::1]:6381":     "host.docker.internal:6381",
		"redis:6379":     "redis:6379",
	}
	for in, want := range cases {
		if got := rc.translate(redisComp(in)).Metadata["redisHost"]; got != want {
			t.Errorf("redisHost %q: got %q want %q", in, got, want)
		}
	}
	pg := statestore.Component{Name: "pg", Type: "state.postgresql",
		Metadata: map[string]string{"connectionString": "host=localhost port=5433 user=u"}}
	if got := rc.translate(pg).Metadata["connectionString"]; got != "host=host.docker.internal port=5433 user=u" {
		t.Errorf("postgres DSN: got %q", got)
	}
	pgURL := statestore.Component{Name: "pg", Type: "state.postgresql",
		Metadata: map[string]string{"connectionString": "postgres://u:p@127.0.0.1:5432/db"}}
	if got := rc.translate(pgURL).Metadata["connectionString"]; got != "postgres://u:p@host.docker.internal:5432/db" {
		t.Errorf("postgres URL: got %q", got)
	}
	mongo := statestore.Component{Name: "m", Type: "state.mongodb",
		Metadata: map[string]string{"host": "localhost:27017"}}
	if got := rc.translate(mongo).Metadata["host"]; got != "host.docker.internal:27017" {
		t.Errorf("mongodb host: got %q", got)
	}
}

// An aspire dashboard run as a host executable shares the host's loopback.
func TestTranslateAspireHostExecutableUnchanged(t *testing.T) {
	rc := &reconciler{aspireContainer: aspireContainer(ModeAspire, false)}
	if got := rc.translate(redisComp("localhost:6379")).Metadata["redisHost"]; got != "localhost:6379" {
		t.Fatalf("redisHost: got %q want localhost:6379", got)
	}
}

// Compose container posture passes addresses through: localhost there is the
// user's own choice inside the compose network.
func TestTranslateComposeLoopbackUnchanged(t *testing.T) {
	rc := &reconciler{aspireContainer: aspireContainer(ModeCompose, true)}
	if got := rc.translate(redisComp("localhost:6379")).Metadata["redisHost"]; got != "localhost:6379" {
		t.Fatalf("redisHost: got %q want localhost:6379", got)
	}
}
