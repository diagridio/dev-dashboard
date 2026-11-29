// Command actorapp is a minimal Dapr actor app used only by the e2e tests.
// It hosts one actor type, Counter, and on start seeds actors a, b and c
// (one saved "count" state key each, set to SEED_COUNT, default 1), a
// reminder "tick" on a and a timer "beat" on a. It serves /dapr/config with
// actorIdleTimeout 15m so the dashboard has a non-default value to show.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/dapr/go-sdk/actor"
	"github.com/dapr/go-sdk/actor/runtime"
	"github.com/dapr/go-sdk/client"
	daprd "github.com/dapr/go-sdk/service/http"
	"github.com/go-chi/chi/v5"
)

const actorType = "Counter"

// Counter keeps one integer in actor state under the key "count".
type Counter struct {
	actor.ServerImplBaseCtx
}

func (*Counter) Type() string { return actorType }

// Increment adds one to the saved count and returns it.
func (c *Counter) Increment(ctx context.Context) (int, error) {
	n := 0
	sm := c.GetStateManager()
	if ok, _ := sm.Contains(ctx, "count"); ok {
		if err := sm.Get(ctx, "count", &n); err != nil {
			return 0, err
		}
	}
	n++
	return n, sm.Set(ctx, "count", n)
}

// Set saves n as the count and returns it.
func (c *Counter) Set(ctx context.Context, n int) (int, error) {
	return n, c.GetStateManager().Set(ctx, "count", n)
}

// Get returns the saved count.
func (c *Counter) Get(ctx context.Context) (int, error) {
	n := 0
	sm := c.GetStateManager()
	if ok, _ := sm.Contains(ctx, "count"); ok {
		if err := sm.Get(ctx, "count", &n); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// Beat is the timer callback.
func (c *Counter) Beat(ctx context.Context) error { return nil }

// ReminderCall handles the reminder "tick".
func (c *Counter) ReminderCall(name string, data []byte, due, period string) {}

func main() {
	port := os.Getenv("APP_PORT")
	if port == "" {
		port = "6006"
	}
	mux := chi.NewRouter()
	// Dapr's SDK does not expose actorIdleTimeout, so answer /dapr/config
	// here with the SDK's entities plus the timeout.
	mux.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/dapr/config" {
				next.ServeHTTP(w, r)
				return
			}
			raw, err := runtime.GetActorRuntimeInstanceContext().GetJSONSerializedConfig()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			var cfg map[string]any
			if err := json.Unmarshal(raw, &cfg); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			cfg["actorIdleTimeout"] = "15m"
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(cfg)
		})
	})
	s := daprd.NewServiceWithMux(":"+port, mux)
	s.RegisterActorImplFactoryContext(func() actor.ServerContext { return &Counter{} })

	go func() {
		if err := seed(); err != nil {
			log.Fatalf("seed: %v", err)
		}
	}()
	log.Fatal(s.Start())
}

func seed() error {
	count := 1
	if v := os.Getenv("SEED_COUNT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("SEED_COUNT: %w", err)
		}
		count = n
	}
	c, err := client.NewClient()
	if err != nil {
		return err
	}
	ctx := context.Background()
	call := func(id, method string, data []byte) error {
		var err error
		// The sidecar needs a moment to reach the app and placement.
		for i := 0; i < 60; i++ {
			_, err = c.InvokeActor(ctx, &client.InvokeActorRequest{ActorType: actorType, ActorID: id, Method: method, Data: data})
			if err == nil {
				return nil
			}
			time.Sleep(time.Second)
		}
		return err
	}
	for _, id := range []string{"a", "b", "c"} {
		if err := call(id, "Set", []byte(strconv.Itoa(count))); err != nil {
			return err
		}
	}
	if err := c.RegisterActorReminder(ctx, &client.RegisterActorReminderRequest{
		ActorType: actorType, ActorID: "a", Name: "tick", DueTime: "1h", Period: "1h",
	}); err != nil {
		return fmt.Errorf("reminder: %w", err)
	}
	if err := c.RegisterActorTimer(ctx, &client.RegisterActorTimerRequest{
		ActorType: actorType, ActorID: "a", Name: "beat", DueTime: "1h", Period: "1h", CallBack: "Beat",
	}); err != nil {
		return fmt.Errorf("timer: %w", err)
	}
	sdk := "unknown"
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, d := range bi.Deps {
			if d.Path == "github.com/dapr/go-sdk" {
				sdk = d.Version
			}
		}
	}
	fmt.Println("ACTORS_SEEDED go-sdk", sdk)
	return nil
}
