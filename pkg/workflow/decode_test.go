//go:build unit

package workflow

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/dapr/durabletask-go/api/protos"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestDecodeExecutionRunning(t *testing.T) {
	now := timestamppb.Now()
	history := []*protos.HistoryEvent{
		{EventId: -1, Timestamp: now, EventType: &protos.HistoryEvent_WorkflowStarted{WorkflowStarted: &protos.WorkflowStartedEvent{}}},
		{EventId: 0, Timestamp: now, EventType: &protos.HistoryEvent_ExecutionStarted{ExecutionStarted: &protos.ExecutionStartedEvent{
			Name:  "OrderWorkflow",
			Input: &wrapperspb.StringValue{Value: `{"id":1}`},
		}}},
		{EventId: 1, Timestamp: now, EventType: &protos.HistoryEvent_TaskScheduled{TaskScheduled: &protos.TaskScheduledEvent{Name: "Charge"}}},
	}
	ex := DecodeExecution("order", "inst-1", history, "step 2/3")

	require.Equal(t, "order", ex.AppID)
	require.Equal(t, "inst-1", ex.InstanceID)
	require.Equal(t, "OrderWorkflow", ex.Name)
	require.Equal(t, StatusRunning, ex.Status)
	require.NotNil(t, ex.CreatedAt)
	require.Nil(t, ex.LastUpdatedAt) // not terminal
	require.NotNil(t, ex.Input)
	require.Equal(t, `{"id":1}`, *ex.Input)
	require.Equal(t, "step 2/3", ex.CustomStatus)
	require.Len(t, ex.History, 3)
	require.Equal(t, "ExecutionStarted", ex.History[1].Type)
	require.Equal(t, "Charge", ex.History[2].Name)
	require.Equal(t, 0, ex.ReplayCount)
	require.Equal(t, "OrchestratorStarted", ex.History[0].Type)
}

func TestDecodeExecutionReplayCount(t *testing.T) {
	now := timestamppb.Now()
	history := []*protos.HistoryEvent{
		{EventId: -1, Timestamp: now, EventType: &protos.HistoryEvent_WorkflowStarted{WorkflowStarted: &protos.WorkflowStartedEvent{}}},
		{EventId: -1, Timestamp: now, EventType: &protos.HistoryEvent_WorkflowStarted{WorkflowStarted: &protos.WorkflowStartedEvent{}}},
		{EventId: 0, Timestamp: now, EventType: &protos.HistoryEvent_ExecutionStarted{ExecutionStarted: &protos.ExecutionStartedEvent{
			Name: "OrderWorkflow",
		}}},
	}
	ex := DecodeExecution("order", "inst-3", history, "")
	require.Equal(t, 1, ex.ReplayCount)
}

func TestDecodeExecutionCompleted(t *testing.T) {
	now := timestamppb.Now()
	history := []*protos.HistoryEvent{
		{EventId: 0, Timestamp: now, EventType: &protos.HistoryEvent_ExecutionStarted{ExecutionStarted: &protos.ExecutionStartedEvent{Name: "W"}}},
		{EventId: 1, Timestamp: now, EventType: &protos.HistoryEvent_ExecutionCompleted{ExecutionCompleted: &protos.ExecutionCompletedEvent{
			WorkflowStatus: protos.OrchestrationStatus_ORCHESTRATION_STATUS_COMPLETED,
			Result:         &wrapperspb.StringValue{Value: `"done"`},
		}}},
	}
	ex := DecodeExecution("order", "inst-2", history, "")
	require.Equal(t, StatusCompleted, ex.Status)
	require.NotNil(t, ex.LastUpdatedAt)
	require.NotNil(t, ex.Output)
	require.Equal(t, `"done"`, *ex.Output)
}

func TestDecodeExecutionParentInstanceID(t *testing.T) {
	now := timestamppb.Now()
	history := []*protos.HistoryEvent{
		{EventId: 0, Timestamp: now, EventType: &protos.HistoryEvent_ExecutionStarted{ExecutionStarted: &protos.ExecutionStartedEvent{
			Name: "ChildWorkflow",
			ParentInstance: &protos.ParentInstanceInfo{
				WorkflowInstance: &protos.WorkflowInstance{InstanceId: "parent-inst-1"},
			},
		}}},
	}
	ex := DecodeExecution("order", "child-inst-1", history, "")
	require.Equal(t, "parent-inst-1", ex.ParentInstanceID)
}

func i32(v int32) *int32 { return &v }

func TestDecodeScheduledID(t *testing.T) {
	now := timestamppb.Now()
	history := []*protos.HistoryEvent{
		{EventId: 0, Timestamp: now, EventType: &protos.HistoryEvent_ExecutionStarted{ExecutionStarted: &protos.ExecutionStartedEvent{Name: "W"}}},
		{EventId: 1, Timestamp: now, EventType: &protos.HistoryEvent_TaskScheduled{TaskScheduled: &protos.TaskScheduledEvent{Name: "A"}}},
		{EventId: 2, Timestamp: now, EventType: &protos.HistoryEvent_TaskCompleted{TaskCompleted: &protos.TaskCompletedEvent{TaskScheduledId: 1, Result: &wrapperspb.StringValue{Value: `"ok"`}}}},
		{EventId: 3, Timestamp: now, EventType: &protos.HistoryEvent_TaskScheduled{TaskScheduled: &protos.TaskScheduledEvent{Name: "B"}}},
		{EventId: 4, Timestamp: now, EventType: &protos.HistoryEvent_TaskFailed{TaskFailed: &protos.TaskFailedEvent{TaskScheduledId: 3}}},
		{EventId: 5, Timestamp: now, EventType: &protos.HistoryEvent_TimerCreated{TimerCreated: &protos.TimerCreatedEvent{}}},
		{EventId: 6, Timestamp: now, EventType: &protos.HistoryEvent_TimerFired{TimerFired: &protos.TimerFiredEvent{TimerId: 5}}},
		{EventId: 7, Timestamp: now, EventType: &protos.HistoryEvent_ChildWorkflowInstanceCreated{ChildWorkflowInstanceCreated: &protos.ChildWorkflowInstanceCreatedEvent{InstanceId: "c1", Name: "Child"}}},
		{EventId: 8, Timestamp: now, EventType: &protos.HistoryEvent_ChildWorkflowInstanceCompleted{ChildWorkflowInstanceCompleted: &protos.ChildWorkflowInstanceCompletedEvent{TaskScheduledId: 7, Result: &wrapperspb.StringValue{Value: `"cdone"`}}}},
		{EventId: 9, Timestamp: now, EventType: &protos.HistoryEvent_ChildWorkflowInstanceFailed{ChildWorkflowInstanceFailed: &protos.ChildWorkflowInstanceFailedEvent{TaskScheduledId: 7}}},
	}
	ex := DecodeExecution("app", "inst", history, "")

	byType := map[string]HistoryEvent{}
	for _, e := range ex.History {
		byType[e.Type] = e
	}

	require.NotNil(t, byType["TaskCompleted"].ScheduledID)
	require.Equal(t, int32(1), *byType["TaskCompleted"].ScheduledID)
	require.Equal(t, `"ok"`, *byType["TaskCompleted"].Output)

	require.NotNil(t, byType["TaskFailed"].ScheduledID)
	require.Equal(t, int32(3), *byType["TaskFailed"].ScheduledID)

	require.NotNil(t, byType["TimerFired"].ScheduledID)
	require.Equal(t, int32(5), *byType["TimerFired"].ScheduledID)

	require.Equal(t, "SubOrchestrationCompleted", byType["SubOrchestrationCompleted"].Type)
	require.NotNil(t, byType["SubOrchestrationCompleted"].ScheduledID)
	require.Equal(t, int32(7), *byType["SubOrchestrationCompleted"].ScheduledID)
	require.Equal(t, `"cdone"`, *byType["SubOrchestrationCompleted"].Output)

	require.Equal(t, "SubOrchestrationFailed", byType["SubOrchestrationFailed"].Type)
	require.NotNil(t, byType["SubOrchestrationFailed"].ScheduledID)
	require.Equal(t, int32(7), *byType["SubOrchestrationFailed"].ScheduledID)

	// Start events carry no back-reference.
	require.Nil(t, byType["TaskScheduled"].ScheduledID)
}

func TestDecodeSubOrchestrationCreated(t *testing.T) {
	now := timestamppb.Now()
	history := []*protos.HistoryEvent{
		{EventId: 0, Timestamp: now, EventType: &protos.HistoryEvent_ExecutionStarted{ExecutionStarted: &protos.ExecutionStartedEvent{Name: "ParentWorkflow"}}},
		{EventId: 1, Timestamp: now, EventType: &protos.HistoryEvent_ChildWorkflowInstanceCreated{ChildWorkflowInstanceCreated: &protos.ChildWorkflowInstanceCreatedEvent{
			InstanceId: "child-inst-9",
			Name:       "ChildWorkflow",
		}}},
	}
	ex := DecodeExecution("order", "parent-inst-1", history, "")
	require.Equal(t, "", ex.ParentInstanceID) // parent has no parent
	require.Len(t, ex.History, 2)
	require.Equal(t, "SubOrchestrationCreated", ex.History[1].Type)
	require.Equal(t, "ChildWorkflow", ex.History[1].Name)
	require.Equal(t, "child-inst-9", ex.History[1].InstanceID)
}

func TestDecodeTaskAndSubOrchFailureDetails(t *testing.T) {
	now := timestamppb.Now()
	history := []*protos.HistoryEvent{
		{EventId: 0, Timestamp: now, EventType: &protos.HistoryEvent_ExecutionStarted{ExecutionStarted: &protos.ExecutionStartedEvent{Name: "W"}}},
		{EventId: 1, Timestamp: now, EventType: &protos.HistoryEvent_TaskScheduled{TaskScheduled: &protos.TaskScheduledEvent{Name: "Charge"}}},
		{EventId: 2, Timestamp: now, EventType: &protos.HistoryEvent_TaskFailed{TaskFailed: &protos.TaskFailedEvent{
			TaskScheduledId: 1,
			FailureDetails: &protos.TaskFailureDetails{
				ErrorType:    "ChargeError",
				ErrorMessage: "card declined",
				StackTrace:   &wrapperspb.StringValue{Value: "at Charge()\n at Run()"},
			},
		}}},
		{EventId: 3, Timestamp: now, EventType: &protos.HistoryEvent_ChildWorkflowInstanceFailed{ChildWorkflowInstanceFailed: &protos.ChildWorkflowInstanceFailedEvent{
			TaskScheduledId: 1,
			FailureDetails: &protos.TaskFailureDetails{
				ErrorType:    "ChildError",
				ErrorMessage: "child boom",
			},
		}}},
	}
	ex := DecodeExecution("order", "inst-tf", history, "")

	byType := map[string]HistoryEvent{}
	for _, e := range ex.History {
		byType[e.Type] = e
	}

	tf := byType["TaskFailed"]
	require.NotNil(t, tf.FailureDetails)
	require.Equal(t, "ChargeError", tf.FailureDetails.ErrorType)
	require.Equal(t, "card declined", tf.FailureDetails.Message)
	require.Equal(t, "at Charge()\n at Run()", tf.FailureDetails.StackTrace)

	sf := byType["SubOrchestrationFailed"]
	require.NotNil(t, sf.FailureDetails)
	require.Equal(t, "ChildError", sf.FailureDetails.ErrorType)
	require.Equal(t, "child boom", sf.FailureDetails.Message)
	require.Equal(t, "", sf.FailureDetails.StackTrace) // none provided
}

func TestDecodeExecutionFailed(t *testing.T) {
	now := timestamppb.Now()
	history := []*protos.HistoryEvent{
		{EventId: 0, Timestamp: now, EventType: &protos.HistoryEvent_ExecutionStarted{ExecutionStarted: &protos.ExecutionStartedEvent{Name: "W"}}},
		{EventId: 1, Timestamp: now, EventType: &protos.HistoryEvent_ExecutionCompleted{ExecutionCompleted: &protos.ExecutionCompletedEvent{
			WorkflowStatus: protos.OrchestrationStatus_ORCHESTRATION_STATUS_FAILED,
			FailureDetails: &protos.TaskFailureDetails{
				ErrorType:    "System.InvalidOperationException",
				ErrorMessage: "boom",
				StackTrace:   &wrapperspb.StringValue{Value: "at Foo()\n at Bar()"},
			},
		}}},
	}
	ex := DecodeExecution("order", "inst-f", history, "")

	require.Equal(t, StatusFailed, ex.Status)

	// Workflow-level failure details populated, incl. stack trace.
	require.NotNil(t, ex.FailureDetails)
	require.Equal(t, "System.InvalidOperationException", ex.FailureDetails.ErrorType)
	require.Equal(t, "boom", ex.FailureDetails.Message)
	require.Equal(t, "at Foo()\n at Bar()", ex.FailureDetails.StackTrace)

	// Terminal event re-typed to ExecutionFailed with its own failure details.
	last := ex.History[len(ex.History)-1]
	require.Equal(t, "ExecutionFailed", last.Type)
	require.NotNil(t, last.FailureDetails)
	require.Equal(t, "boom", last.FailureDetails.Message)
	require.Nil(t, last.Output)
}

func TestDecodeExecutionCompletedNoFailure(t *testing.T) {
	now := timestamppb.Now()
	history := []*protos.HistoryEvent{
		{EventId: 0, Timestamp: now, EventType: &protos.HistoryEvent_ExecutionStarted{ExecutionStarted: &protos.ExecutionStartedEvent{Name: "W"}}},
		{EventId: 1, Timestamp: now, EventType: &protos.HistoryEvent_ExecutionCompleted{ExecutionCompleted: &protos.ExecutionCompletedEvent{
			WorkflowStatus: protos.OrchestrationStatus_ORCHESTRATION_STATUS_COMPLETED,
			Result:         &wrapperspb.StringValue{Value: `"done"`},
		}}},
	}
	ex := DecodeExecution("order", "inst-ok", history, "")
	last := ex.History[len(ex.History)-1]
	require.Equal(t, "ExecutionCompleted", last.Type)
	require.Nil(t, last.FailureDetails)
	require.NotNil(t, last.Output)
	require.Equal(t, `"done"`, *last.Output)
}

func TestHistoryLength(t *testing.T) {
	pb := func(n uint64) []byte {
		b, err := proto.Marshal(&protos.BackendWorkflowStateMetadata{HistoryLength: n, Generation: 1})
		require.NoError(t, err)
		return b
	}
	cases := []struct {
		name   string
		meta   []byte
		wantN  uint64
		wantOK bool
	}{
		{"proto", pb(12), 12, true},
		{"proto zero length", pb(0), 0, false},
		{"proto at bound", pb(maxHistoryEntries), maxHistoryEntries, true},
		{"proto over bound", pb(maxHistoryEntries + 1), maxHistoryEntries + 1, false},
		{"legacy json", []byte(`{"InboxLength":0,"HistoryLength":3,"Generation":2}`), 3, true},
		{"legacy json lower-case keys", []byte(`{"historyLength":4}`), 4, true},
		{"empty json object", []byte(`{}`), 0, false},
		{"json-looking garbage", []byte(`{not json`), 0, false},
		{"nil", nil, 0, false},
		{"empty", []byte{}, 0, false},
		{"binary garbage", []byte{0xff, 0xff, 0xff}, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n, ok := historyLength(c.meta)
			require.Equal(t, c.wantOK, ok)
			if c.wantOK {
				require.Equal(t, c.wantN, n)
			}
		})
	}
}

func timerHistory(base time.Time, ev *protos.TimerCreatedEvent) []*protos.HistoryEvent {
	ts := timestamppb.New(base)
	return []*protos.HistoryEvent{
		{EventId: -1, Timestamp: ts, EventType: &protos.HistoryEvent_WorkflowStarted{WorkflowStarted: &protos.WorkflowStartedEvent{}}},
		{EventId: 0, Timestamp: ts, EventType: &protos.HistoryEvent_ExecutionStarted{ExecutionStarted: &protos.ExecutionStartedEvent{Name: "Wf"}}},
		{EventId: 1, Timestamp: ts, EventType: &protos.HistoryEvent_TimerCreated{TimerCreated: ev}},
	}
}

func TestDecodeTimerCreatedOrigins(t *testing.T) {
	base := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	fireAt := base.Add(10 * time.Minute)
	approve := "approve"

	tests := []struct {
		name       string
		event      *protos.TimerCreatedEvent
		wantName   string
		wantOrigin *TimerOrigin
	}{
		{
			name: "externalEvent",
			event: &protos.TimerCreatedEvent{
				FireAt: timestamppb.New(fireAt),
				Name:   &approve,
				Origin: &protos.TimerCreatedEvent_ExternalEvent{ExternalEvent: &protos.TimerOriginExternalEvent{Name: "approve"}},
			},
			wantName:   "approve",
			wantOrigin: &TimerOrigin{Kind: "externalEvent", EventName: "approve"},
		},
		{
			name: "activityRetry",
			event: &protos.TimerCreatedEvent{
				FireAt: timestamppb.New(fireAt),
				Origin: &protos.TimerCreatedEvent_ActivityRetry{ActivityRetry: &protos.TimerOriginActivityRetry{TaskExecutionId: "te-1"}},
			},
			wantOrigin: &TimerOrigin{Kind: "activityRetry", TaskExecutionID: "te-1"},
		},
		{
			name: "childWorkflowRetry",
			event: &protos.TimerCreatedEvent{
				FireAt: timestamppb.New(fireAt),
				Origin: &protos.TimerCreatedEvent_ChildWorkflowRetry{ChildWorkflowRetry: &protos.TimerOriginChildWorkflowRetry{InstanceId: "child-1"}},
			},
			wantOrigin: &TimerOrigin{Kind: "childWorkflowRetry", InstanceID: "child-1"},
		},
		{
			name: "createTimer",
			event: &protos.TimerCreatedEvent{
				FireAt: timestamppb.New(fireAt),
				Origin: &protos.TimerCreatedEvent_CreateTimer{CreateTimer: &protos.TimerOriginCreateTimer{}},
			},
			wantOrigin: &TimerOrigin{Kind: "createTimer"},
		},
		{
			name:       "no origin",
			event:      &protos.TimerCreatedEvent{FireAt: timestamppb.New(fireAt)},
			wantOrigin: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ex := DecodeExecution("app", "inst", timerHistory(base, tt.event), "")
			ev := ex.History[2]
			require.Equal(t, "TimerCreated", ev.Type)
			require.Equal(t, tt.wantName, ev.Name)
			require.Equal(t, tt.wantOrigin, ev.TimerOrigin)
			require.NotNil(t, ev.FireAt)
			require.True(t, fireAt.Equal(*ev.FireAt))
		})
	}
}

func TestDecodeTimerCreatedSentinelHasNoFireAt(t *testing.T) {
	base := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	ev := &protos.TimerCreatedEvent{
		FireAt: &timestamppb.Timestamp{Seconds: 253402300799, Nanos: 999999999},
		Origin: &protos.TimerCreatedEvent_ExternalEvent{ExternalEvent: &protos.TimerOriginExternalEvent{Name: "approve"}},
	}
	ex := DecodeExecution("app", "inst", timerHistory(base, ev), "")
	require.Nil(t, ex.History[2].FireAt)
	require.NotNil(t, ex.History[2].TimerOrigin)
	require.Equal(t, "externalEvent", ex.History[2].TimerOrigin.Kind)
}

func TestDecodeTimerCreatedNearSentinelKeepsFireAt(t *testing.T) {
	base := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	ev := &protos.TimerCreatedEvent{
		FireAt: &timestamppb.Timestamp{Seconds: 253402300799, Nanos: 999999998},
		Origin: &protos.TimerCreatedEvent_ExternalEvent{ExternalEvent: &protos.TimerOriginExternalEvent{Name: "approve"}},
	}
	ex := DecodeExecution("app", "inst", timerHistory(base, ev), "")
	require.NotNil(t, ex.History[2].FireAt, "only the exact sentinel means no timeout")
}

func TestHistoryEventJSONOmitsSentinelFireAt(t *testing.T) {
	base := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	ev := &protos.TimerCreatedEvent{
		Name:   proto.String("approve"),
		FireAt: &timestamppb.Timestamp{Seconds: 253402300799, Nanos: 999999999},
		Origin: &protos.TimerCreatedEvent_ExternalEvent{ExternalEvent: &protos.TimerOriginExternalEvent{Name: "approve"}},
	}
	ex := DecodeExecution("app", "inst", timerHistory(base, ev), "")
	b, err := json.Marshal(ex.History[2])
	require.NoError(t, err)
	require.NotContains(t, string(b), `"fireAt"`)
	require.Contains(t, string(b), `"timerOrigin":{"kind":"externalEvent","eventName":"approve"}`)
}

func TestDecodeTaskScheduledTaskExecutionID(t *testing.T) {
	now := timestamppb.Now()
	history := []*protos.HistoryEvent{
		{EventId: -1, Timestamp: now, EventType: &protos.HistoryEvent_WorkflowStarted{WorkflowStarted: &protos.WorkflowStartedEvent{}}},
		{EventId: 0, Timestamp: now, EventType: &protos.HistoryEvent_ExecutionStarted{ExecutionStarted: &protos.ExecutionStartedEvent{Name: "Wf"}}},
		{EventId: 1, Timestamp: now, EventType: &protos.HistoryEvent_TaskScheduled{TaskScheduled: &protos.TaskScheduledEvent{Name: "Charge", TaskExecutionId: "te-1"}}},
	}
	ex := DecodeExecution("app", "inst", history, "")
	require.Equal(t, "te-1", ex.History[2].TaskExecutionID)
}
