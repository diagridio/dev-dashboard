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

// actorExpect is what the actor pages must show for a seeded app. Timer ""
// skips the timer check (timers are read on Dapr 1.19 only).
type actorExpect struct {
	AppID, Type string
	IDs         []string
	Reminder    string
	Timer       string
}

// assertActors checks the Actors API against a seeded actorapp: the type
// row (with at least len(IDs) actors and the app's 15m idle timeout), the
// actor IDs, one actor's state, reminder and timer, a live invoke, and that no
// section reports itself unavailable.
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
	require.Equal(t, "15m", row.Config.IdleTimeout)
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
	require.Nil(t, detail.RemindersUnavailable)
	var ids []string
	for _, id := range detail.IDs {
		ids = append(ids, id.ID)
	}
	require.Subset(t, ids, want.IDs)

	// The first expected ID carries the reminder and timer.
	first := want.IDs[0]
	var actor actors.ActorDetail
	body, status = getJSON(t, baseURL, typePath+"/"+url.PathEscape(first))
	require.Equal(t, http.StatusOK, status, body)
	require.NoError(t, json.Unmarshal([]byte(body), &actor))
	require.Nil(t, actor.StateUnavailable, "state unavailable: %v", actor.StateUnavailable)
	require.Nil(t, actor.RemindersUnavailable, "reminders unavailable: %v", actor.RemindersUnavailable)
	require.Nil(t, actor.TimersUnavailable, "timers unavailable: %v", actor.TimersUnavailable)

	hasCount := false
	for _, it := range actor.State {
		if strings.HasSuffix(it.Key, "||"+first+"||count") || it.LogicalKey == "count" {
			hasCount = true
		}
	}
	require.True(t, hasCount, "state has no count key: %+v", actor.State)

	if want.Reminder != "" {
		var names []string
		for _, r := range actor.Reminders {
			names = append(names, r.Name)
		}
		require.Contains(t, names, want.Reminder)
	}
	if want.Timer != "" {
		var names []string
		for _, r := range actor.Timers {
			names = append(names, r.Name)
		}
		require.Contains(t, names, want.Timer)
	}

	// Invoke Get on the first actor through the dashboard.
	payload, err := json.Marshal(actors.InvokeRequest{Method: "Get", Verb: "POST"})
	require.NoError(t, err)
	res, err := http.Post(baseURL+typePath+"/"+url.PathEscape(first)+"/invoke", "application/json", strings.NewReader(string(payload)))
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	require.Equal(t, http.StatusOK, res.StatusCode)
	var inv actors.InvokeResult
	require.NoError(t, json.NewDecoder(res.Body).Decode(&inv))
	require.Equal(t, http.StatusOK, inv.Status, "invoke Get: %+v", inv)
}
