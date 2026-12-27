package collie

import "encoding/json"

// Ledger timestamps are Unix milliseconds in UTC. Zero denotes an unset time.

type TaskScope struct {
	Allow   []string `json:"allow"`
	Exclude []string `json:"exclude"`
}

type AcceptanceCriterion struct {
	ID    string `json:"id"`
	Check string `json:"check"`
}

type DispatchContractV1 struct {
	HighImpact        bool                  `json:"high_impact,omitempty"`
	TaskID            string                `json:"task_id"`
	ReviewOfTaskID    string                `json:"review_of_task_id,omitempty"`
	ParentTaskID      string                `json:"parent_task_id"`
	ThreadID          string                `json:"thread_id"`
	ProjectID         string                `json:"project_id"`
	Role              string                `json:"role"`
	ContractVersion   int                   `json:"contract_version"`
	Goal              string                `json:"goal"`
	Scope             TaskScope             `json:"scope"`
	Acceptance        []AcceptanceCriterion `json:"acceptance"`
	PermissionCeiling []string              `json:"permission_ceiling"`
}

type Task struct {
	DispatchContractV1
	ReviewProgress
	ScheduleState   ScheduleState `json:"schedule_state"`
	ReviewState     ReviewState   `json:"review_state"`
	LatestAttemptID string        `json:"latest_attempt_id"`
	Revision        int64         `json:"revision"`
	CreatedAt       int64         `json:"created_at"`
	UpdatedAt       int64         `json:"updated_at"`
}

type ReviewProgress struct {
	PassedCriteria        []ReportCheck `json:"passed_criteria,omitempty"`
	FailedCriteria        []ReportCheck `json:"failed_criteria,omitempty"`
	NoProgressReworkCount int           `json:"no_progress_rework_count,omitempty"`
	EscalationSuggested   bool          `json:"escalation_suggested,omitempty"`
	SuggestedActions      []string      `json:"suggested_actions,omitempty"`
}

type AttemptSpec struct {
	Identity          *dispatchIdentity `json:"identity,omitempty"`
	Driver            string            `json:"driver,omitempty"`
	HandleID          string            `json:"handle_id,omitempty"`
	Epoch             uint64            `json:"epoch,omitempty"`
	ReworkMode        string            `json:"rework_mode,omitempty"`
	PreviousAttemptID string            `json:"previous_attempt_id,omitempty"`
	Cwd               string            `json:"cwd,omitempty"`
	BaseSHA           string            `json:"base_sha,omitempty"`
	DispatchHash      string            `json:"dispatch_hash,omitempty"`
	AttemptID         string            `json:"attempt_id"`
	TaskID            string            `json:"task_id"`
	Machine           string            `json:"machine"`
	Engine            string            `json:"engine"`
	RequestedModel    string            `json:"requested_model"`
	ActualModel       string            `json:"actual_model,omitempty"`
	ActualEffort      string            `json:"actual_effort,omitempty"`
	Effort            string            `json:"effort"`
	WorkerName        string            `json:"worker_name"`
}

type TaskAttempt struct {
	AttemptSpec
	Seq             int    `json:"seq"`
	PaneID          string `json:"pane_id"`
	NativeSessionID string `json:"native_session_id"`
	InstanceEpoch   string `json:"instance_epoch"`
	Status          string `json:"status"`
	StartedAt       int64  `json:"started_at"`
	EndedAt         int64  `json:"ended_at"`
	AckState        string `json:"ack_state"`
	HeadSHA         string `json:"head_sha,omitempty"`
	DiffHash        string `json:"diff_hash,omitempty"`
}

type NodeReceipt struct {
	HandleID        string `json:"handle_id,omitempty"`
	Phase           string `json:"phase,omitempty"`
	TaskID          string `json:"task_id"`
	AttemptID       string `json:"attempt_id"`
	ActualModel     string `json:"actual_model"`
	PaneID          string `json:"pane_id"`
	NativeSessionID string `json:"native_session_id"`
	InstanceEpoch   string `json:"instance_epoch"`
	AckState        string `json:"ack_state"`
}

type ReportCheck struct {
	ID       string `json:"id"`
	Outcome  string `json:"outcome"`
	Evidence string `json:"evidence"`
}

type ReportArtifact struct {
	Name string `json:"name"`
	URI  string `json:"uri"`
}

type MemoryProposal struct {
	Text      string `json:"text"`
	Rationale string `json:"rationale"`
}

type ReportPayloadV1 struct {
	EventID         string           `json:"event_id"`
	TaskID          string           `json:"task_id"`
	AttemptID       string           `json:"attempt_id"`
	Seq             int              `json:"seq"`
	Kind            string           `json:"kind"`
	Summary         string           `json:"summary"`
	Wake            bool             `json:"wake,omitempty"`
	Checks          []ReportCheck    `json:"checks"`
	Artifacts       []ReportArtifact `json:"artifacts"`
	Remaining       []string         `json:"remaining"`
	MemoryProposals []MemoryProposal `json:"memory_proposals"`
}

type RequestSpec struct {
	RequestID         string `json:"request_id"`
	TaskID            string `json:"task_id"`
	AttemptID         string `json:"attempt_id"`
	Kind              string `json:"kind"`
	Blocking          bool   `json:"blocking"`
	Prompt            string `json:"prompt"`
	NativeRequestID   string `json:"native_request_id"`
	DialogFingerprint string `json:"dialog_fingerprint"`
}

type TaskRequest struct {
	RequestSpec
	Epoch      uint64          `json:"epoch,omitempty"`
	NativeID   json.RawMessage `json:"native_id,omitempty"`
	Status     string          `json:"status"`
	Resolution string          `json:"resolution"`
	ResolvedBy string          `json:"resolved_by"`
	Version    int64           `json:"version"`
	CreatedAt  int64           `json:"created_at"`
	ResolvedAt int64           `json:"resolved_at"`
}

type TaskEvent struct {
	EventID     string          `json:"event_id"`
	ScopeKey    string          `json:"scope_key"`
	TaskID      string          `json:"task_id"`
	AttemptID   string          `json:"attempt_id"`
	RequestID   string          `json:"request_id"`
	Seq         int             `json:"seq"`
	Kind        string          `json:"kind"`
	AuditOnly   bool            `json:"audit_only"`
	PayloadJSON json.RawMessage `json:"payload_json"`
	CreatedAt   int64           `json:"created_at"`
}

type TaskReceipt struct {
	ScopeKey     string          `json:"scope_key"`
	Kind         string          `json:"kind"`
	PayloadHash  string          `json:"payload_hash"`
	TaskID       string          `json:"task_id"`
	AttemptID    string          `json:"attempt_id"`
	ResponseJSON json.RawMessage `json:"response_json"`
	CreatedAt    int64           `json:"created_at"`
}

type TaskOutbox struct {
	OutboxID    string          `json:"outbox_id"`
	TaskID      string          `json:"task_id"`
	AttemptID   string          `json:"attempt_id"`
	RequestID   string          `json:"request_id"`
	ThreadID    string          `json:"thread_id"`
	EventKind   string          `json:"event_kind"`
	PayloadJSON json.RawMessage `json:"payload_json"`
	Status      string          `json:"status"`
	CreatedAt   int64           `json:"created_at"`
	DeliveredAt int64           `json:"delivered_at"`
}

type ScheduleState string
type ReviewState string
type WorkState string

const (
	ScheduleQueued   ScheduleState = "queued"
	ScheduleStarting ScheduleState = "starting"
	ScheduleRunning  ScheduleState = "running"
	ScheduleBlocked  ScheduleState = "blocked"
	ScheduleTerminal ScheduleState = "terminal"

	ReviewPending   ReviewState = "pending"
	ReviewSubmitted ReviewState = "submitted"
	ReviewAccepted  ReviewState = "accepted"
	ReviewRework    ReviewState = "rework"

	WorkWorking            WorkState = "working"
	WorkWaitingForChildren WorkState = "waiting_for_children"
	WorkResultAvailable    WorkState = "result_available"
	WorkBlocked            WorkState = "blocked"
	WorkDone               WorkState = "done"
)

// DeriveWorkState projects the two durable axes. A submitted result can be
// inspected immediately. Outstanding children or background work indicate a
// wait while execution is active and there is no explicit blocker.
func DeriveWorkState(schedule ScheduleState, review ReviewState, dependenciesPending bool) WorkState {
	switch {
	case review == ReviewAccepted:
		return WorkDone
	case review == ReviewSubmitted:
		return WorkResultAvailable
	case schedule == ScheduleTerminal:
		return WorkDone
	case schedule == ScheduleBlocked:
		return WorkBlocked
	case dependenciesPending:
		return WorkWaitingForChildren
	default:
		return WorkWorking
	}
}
