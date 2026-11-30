//go:build e2e

package e2e_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// approvalInstanceID is the fixture apps' workflow that waits for the
// external event "approve" with no timeout and is then raised.
const approvalInstanceID = "e2e-approval-1"

// waitApprovalDetail polls /api/workflows/<appID>/e2e-approval-1 until it
// returns 200 with the instance completed (so the raised event is in its
// history), and returns that body.
func waitApprovalDetail(t *testing.T, base, appID string, d time.Duration) string {
	t.Helper()
	path := "/api/workflows/" + url.PathEscape(appID) + "/" + approvalInstanceID
	var body string
	var status int
	waitForMsg(t, d, func() bool {
		body, status = getJSON(t, base, path)
		return status == http.StatusOK && strings.Contains(body, `"status":"Completed"`)
	}, func() string {
		return fmt.Sprintf("%s not completed (last status %d): %s", path, status, body)
	})
	return body
}

// assertApprovalWait decodes a /api/workflows/<app>/e2e-approval-1 response
// and asserts, in history order, a TimerCreated for the external event
// "approve" with no fireAt (a wait with no timeout), and later an
// EventRaised named "approve".
func assertApprovalWait(t *testing.T, body string) {
	t.Helper()
	var ex struct {
		History []struct {
			Type        string          `json:"type"`
			Name        string          `json:"name"`
			FireAt      json.RawMessage `json:"fireAt"`
			TimerOrigin *struct {
				Kind      string `json:"kind"`
				EventName string `json:"eventName"`
			} `json:"timerOrigin"`
		} `json:"history"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &ex), body)

	timerIdx, raisedIdx := -1, -1
	for i, ev := range ex.History {
		switch {
		case timerIdx < 0 && ev.Type == "TimerCreated" && ev.TimerOrigin != nil && ev.TimerOrigin.Kind == "externalEvent":
			timerIdx = i
			require.Equal(t, "approve", ev.TimerOrigin.EventName, "timer origin event name")
			require.Truef(t, fireAtAbsent(ev.FireAt), "a wait with no timeout must have no fireAt, got %s", ev.FireAt)
		case timerIdx >= 0 && raisedIdx < 0 && ev.Type == "EventRaised" && ev.Name == "approve":
			raisedIdx = i
		}
	}
	require.GreaterOrEqual(t, timerIdx, 0, "no TimerCreated with an externalEvent origin: %s", body)
	require.Greater(t, raisedIdx, timerIdx, "no EventRaised 'approve' after the timer: %s", body)
}

// requireApprovalWait waits for appID's e2e-approval-1 and asserts its
// external-event wait.
func requireApprovalWait(t *testing.T, base, appID string, d time.Duration) {
	t.Helper()
	assertApprovalWait(t, waitApprovalDetail(t, base, appID, d))
}

// fireAtAbsent reports whether a decoded fireAt means "no timeout": the key is
// missing or explicitly null.
func fireAtAbsent(raw json.RawMessage) bool {
	return len(raw) == 0 || string(raw) == "null"
}
