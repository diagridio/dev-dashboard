package workflow

import "time"

type Status string

const (
	StatusPending    Status = "Pending"
	StatusRunning    Status = "Running"
	StatusCompleted  Status = "Completed"
	StatusFailed     Status = "Failed"
	StatusTerminated Status = "Terminated"
	StatusSuspended  Status = "Suspended"
)

// NormalizeStatus maps a durabletask ORCHESTRATION_STATUS_* string onto the
// six dashboard statuses. Unknown / not-yet-started values map to Pending.
func NormalizeStatus(raw string) Status {
	switch raw {
	case "ORCHESTRATION_STATUS_COMPLETED":
		return StatusCompleted
	case "ORCHESTRATION_STATUS_FAILED":
		return StatusFailed
	case "ORCHESTRATION_STATUS_TERMINATED", "ORCHESTRATION_STATUS_CANCELED":
		return StatusTerminated
	case "ORCHESTRATION_STATUS_SUSPENDED":
		return StatusSuspended
	case "ORCHESTRATION_STATUS_RUNNING", "ORCHESTRATION_STATUS_CONTINUED_AS_NEW", "ORCHESTRATION_STATUS_STALLED":
		return StatusRunning
	default:
		return StatusPending
	}
}

// IsTerminal reports whether a status is final (no further events expected).
func (s Status) IsTerminal() bool {
	return s == StatusCompleted || s == StatusFailed || s == StatusTerminated
}

type FailureDetails struct {
	ErrorType  string `json:"errorType,omitempty"`
	Message    string `json:"message,omitempty"`
	StackTrace string `json:"stackTrace,omitempty"`
}

type HistoryEvent struct {
	SequenceID      int32           `json:"sequenceId"`
	Timestamp       time.Time       `json:"timestamp"`
	Type            string          `json:"type"`
	Name            string          `json:"name,omitempty"`
	InstanceID      string          `json:"instanceId,omitempty"`  // child instance id for SubOrchestrationCreated
	ScheduledID     *int32          `json:"scheduledId,omitempty"` // start event's EventId; set on completion/fired events
	Input           *string         `json:"input,omitempty"`
	Output          *string         `json:"output,omitempty"`
	FailureDetails  *FailureDetails `json:"failureDetails,omitempty"`  // set on TaskFailed / SubOrchestrationFailed / ExecutionFailed
	FireAt          *time.Time      `json:"fireAt,omitempty"`          // TimerCreated: when the timer fires; omitted for the indefinite sentinel
	TimerOrigin     *TimerOrigin    `json:"timerOrigin,omitempty"`     // TimerCreated: what the SDK created the timer for
	TaskExecutionID string          `json:"taskExecutionId,omitempty"` // TaskScheduled: identifies the activity across retries
}

// TimerOrigin says why a timer was created.
type TimerOrigin struct {
	Kind            string `json:"kind"`                      // "createTimer" | "externalEvent" | "activityRetry" | "childWorkflowRetry"
	EventName       string `json:"eventName,omitempty"`       // externalEvent
	TaskExecutionID string `json:"taskExecutionId,omitempty"` // activityRetry
	InstanceID      string `json:"instanceId,omitempty"`      // childWorkflowRetry
}

type ExecutionSummary struct {
	AppID            string     `json:"appId"`
	InstanceID       string     `json:"instanceId"`
	Name             string     `json:"name"`
	Status           Status     `json:"status"`
	ParentInstanceID string     `json:"parentInstanceId,omitempty"` // non-empty ⇒ this is a child workflow
	CreatedAt        *time.Time `json:"createdAt,omitempty"`
	LastUpdatedAt    *time.Time `json:"lastUpdatedAt,omitempty"`
}

type Execution struct {
	ExecutionSummary
	Input          *string         `json:"input,omitempty"`
	Output         *string         `json:"output,omitempty"`
	CustomStatus   string          `json:"customStatus,omitempty"`
	ReplayCount    int             `json:"replayCount"`
	FailureDetails *FailureDetails `json:"failureDetails,omitempty"`
	History        []HistoryEvent  `json:"history"`
}

// ListResult is one page of executions plus the cursor for the next page.
//
// Limitations of the underlying key-cursor paging:
//   - Items are sorted by CreatedAt (newest first) within this page only;
//     the store pages by key order, so there is no global CreatedAt order
//     across pages.
//   - A page may hold fewer than the requested pageSize items — down to
//     zero when a filtered scan hits its per-request cap — while NextToken
//     is still non-empty. Clients must keep paging until NextToken is empty
//     rather than treating a short or empty page as the end.
type ListResult struct {
	Items     []ExecutionSummary `json:"items"`
	NextToken string             `json:"nextToken,omitempty"`
	// StoreError is set when the selected state store could not be opened
	// and the items were read from the apps' sidecars instead. It holds the
	// reason the store could not be opened.
	StoreError string `json:"storeError,omitempty"`
	// SidecarErrors lists the apps whose sidecar could not list workflows
	// while no store was answering for them, so an empty or short list is
	// not mistaken for "no workflows". Unset when a store served the list.
	SidecarErrors []SidecarError `json:"sidecarErrors,omitempty"`
}

// SidecarError is one app's sidecar workflow-listing failure.
type SidecarError struct {
	AppID string `json:"appId"`
	Error string `json:"error"`
}

type StatsResult struct {
	Counts map[Status]int `json:"counts"`
	Total  int            `json:"total"`
}
