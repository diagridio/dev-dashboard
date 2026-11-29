//go:build e2e

package e2e_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/diagridio/dev-dashboard/pkg/actors"
	"github.com/stretchr/testify/require"
)

// timersNeed119 is the reason the dashboard gives for timers on a sidecar
// older than Dapr 1.19.
const timersNeed119 = "requires Dapr 1.19+"

// actorExpect is what the actor pages must show for a seeded app. Timer ""
// skips the timer check (timers are read on Dapr 1.19 only).
type actorExpect struct {
	AppID, Type string
	IDs         []string
	// StateValue is the JSON value every ID's "count" state must hold (the
	// actorapp's SEED_COUNT), so state read from the wrong store fails.
	StateValue string
	// IdleTimeout is the actorIdleTimeout the app reports in /dapr/config.
	IdleTimeout string
	Reminder    string
	Timer       string
}

// assertActors checks the Actors API against a seeded actorapp: the type
// row and the type detail (with at least len(IDs) actors and the app's idle
// timeout), the actor IDs, every ID's "count" state value, the first ID's
// reminder and timer, a live invoke of Get that returns the same value, and
// that no section reports itself unavailable.
func assertActors(t *testing.T, baseURL string, want actorExpect) {
	t.Helper()

	var row actors.TypeRow
	waitFor(t, 60*time.Second, func() bool {
		body, status := getJSON(t, baseURL, "/api/actors?appId="+url.QueryEscape(want.AppID))
		if status != http.StatusOK {
			return false
		}
		var rows []actors.TypeRow
		if json.Unmarshal([]byte(body), &rows) != nil {
			return false
		}
		for _, r := range rows {
			if r.AppID == want.AppID && r.Type == want.Type && r.Count >= len(want.IDs) {
				row = r
				return true
			}
		}
		return false
	})
	require.GreaterOrEqual(t, row.Count, len(want.IDs))
	require.NotNil(t, row.Config, "type row has no config (configUnavailable: %v)", row.ConfigUnavailable)
	require.Equal(t, want.IdleTimeout, row.Config.IdleTimeout)
	require.False(t, row.Config.IdleTimeoutDefault)
	require.Nil(t, row.ConfigUnavailable)
	require.Nil(t, row.RemindersUnavailable)

	typePath := "/api/actors/" + url.PathEscape(row.InstanceKey) + "/" + url.PathEscape(want.Type)

	var detail actors.TypeDetail
	body, status := getJSON(t, baseURL, typePath)
	require.Equal(t, http.StatusOK, status, body)
	require.NoError(t, json.Unmarshal([]byte(body), &detail))
	require.Nil(t, detail.StateUnavailable, "type state unavailable: %v", detail.StateUnavailable)
	require.Nil(t, detail.ConfigUnavailable)
	require.NotNil(t, detail.Config, "type detail has no config")
	require.Equal(t, want.IdleTimeout, detail.Config.IdleTimeout, "type detail idle timeout")
	require.Nil(t, detail.RemindersUnavailable)
	var ids []string
	for _, id := range detail.IDs {
		ids = append(ids, id.ID)
	}
	require.Subset(t, ids, want.IDs)

	// Every expected ID holds exactly one "count" key (logical key
	// "<type>||<id>||count") with the seeded value.
	var first actors.ActorDetail
	for i, id := range want.IDs {
		var actor actors.ActorDetail
		body, status = getJSON(t, baseURL, typePath+"/"+url.PathEscape(id))
		require.Equal(t, http.StatusOK, status, body)
		require.NoError(t, json.Unmarshal([]byte(body), &actor))
		require.Nil(t, actor.StateUnavailable, "actor %s state unavailable: %v", id, actor.StateUnavailable)
		var count []string
		for _, it := range actor.State {
			if it.LogicalKey == want.Type+"||"+id+"||count" {
				count = append(count, it.Preview)
			}
		}
		require.Equal(t, []string{want.StateValue}, count, "actor %s count state: %+v", id, actor.State)
		if i == 0 {
			first = actor
		}
	}

	// The first expected ID carries the reminder and timer.
	require.Nil(t, first.RemindersUnavailable, "reminders unavailable: %v", first.RemindersUnavailable)
	// Timers are listed on Dapr 1.19+ only; when the timer check is off,
	// the panel may say exactly that and nothing else.
	if want.Timer != "" {
		require.Nil(t, first.TimersUnavailable, "timers unavailable: %v", first.TimersUnavailable)
	} else if first.TimersUnavailable != nil {
		require.Equal(t, timersNeed119, first.TimersUnavailable.Reason)
	}

	if want.Reminder != "" {
		var names []string
		for _, r := range first.Reminders {
			names = append(names, r.Name)
		}
		require.Contains(t, names, want.Reminder)
	}
	if want.Timer != "" {
		var names []string
		for _, r := range first.Timers {
			names = append(names, r.Name)
		}
		require.Contains(t, names, want.Timer)
	}

	// Invoke Get on the first actor through the dashboard: it returns the
	// seeded count.
	payload, err := json.Marshal(actors.InvokeRequest{Method: "Get", Verb: "POST"})
	require.NoError(t, err)
	res, err := http.Post(baseURL+typePath+"/"+url.PathEscape(want.IDs[0])+"/invoke", "application/json", strings.NewReader(string(payload)))
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	require.Equal(t, http.StatusOK, res.StatusCode)
	var inv actors.InvokeResult
	require.NoError(t, json.NewDecoder(res.Body).Decode(&inv))
	require.Equal(t, http.StatusOK, inv.Status, "invoke Get: %+v", inv)
	require.Equal(t, want.StateValue, strings.TrimSpace(inv.Body), "invoke Get body: %+v", inv)
}

// withTimerCheck turns the timer check on (timer "beat", which actorapp
// always registers) when appID's sidecar reports Dapr 1.19+; the dashboard
// reads timers on 1.19+ only.
func withTimerCheck(t *testing.T, base string, want actorExpect) actorExpect {
	t.Helper()
	if v := appRuntimeVersion(t, base, want.AppID); runtimeAtLeast(v, 1, 19) {
		want.Timer = "beat"
		t.Logf("%s on daprd %s: timer check on", want.AppID, v)
	} else {
		t.Logf("%s on daprd %s: timer check skipped (needs 1.19+)", want.AppID, v)
	}
	return want
}
