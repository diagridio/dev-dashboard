//go:build e2e

package e2e_test

import "testing"

// TestAssertApprovalWaitAcceptsNullFireAt checks the assertion itself, without a
// runtime: a wait with no timeout may come back with fireAt absent or as an
// explicit JSON null, and both mean "no timeout".
func TestAssertApprovalWaitAcceptsNullFireAt(t *testing.T) {
	for name, fireAt := range map[string]string{"absent": "", "null": `"fireAt":null,`} {
		t.Run(name, func(t *testing.T) {
			body := `{"history":[` +
				`{"type":"TimerCreated","name":"approve",` + fireAt + `"timerOrigin":{"kind":"externalEvent","eventName":"approve"}},` +
				`{"type":"EventRaised","name":"approve"}]}`
			assertApprovalWait(t, body)
		})
	}
}
