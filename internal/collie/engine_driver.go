package collie

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// An empty driver is the legacy default on older worker rows.
func structuredDriver(driver string) bool {
	return driver != "" && driver != "legacy" && driver != "rpc"
}

type EngineDriver interface {
	Caps() Capabilities
	Events() <-chan EngineEvent
	Open(context.Context, OpenSpec) (SessionRef, error)
	Send(context.Context, SendSpec) (TurnRef, error)
	Interrupt(context.Context, TurnRef) error
	Answer(context.Context, AnswerSpec) error
	Snapshot(context.Context) (SessionSnapshot, error)
	Close(context.Context) error
}

type Capabilities struct {
	Resume          bool `json:"resume"`
	Interrupt       bool `json:"interrupt"`
	CommandApproval bool `json:"commandApproval"`
	UserInput       bool `json:"userInput"`
}

type OpenSpec struct {
	RouterLimits   *codexLimits      `json:"routerLimits,omitempty"`
	Identity       *dispatchIdentity `json:"identity,omitempty"`
	Driver         string            `json:"driver,omitempty"`
	Mode           string            `json:"mode,omitempty"`
	ApprovalPolicy string            `json:"approvalPolicy,omitempty"`
	Sandbox        string            `json:"sandbox,omitempty"`
	WorkerID       string            `json:"workerId"`
	HandleID       string            `json:"handleId"`
	Epoch          uint64            `json:"epoch"`
	ThreadID       string            `json:"threadId,omitempty"` // Empty starts a new thread.
	Cwd            string            `json:"cwd,omitempty"`
	Model          string            `json:"model,omitempty"`
	Effort         string            `json:"effort,omitempty"`
}

type SessionRef struct {
	WorkerID string `json:"workerId"`
	HandleID string `json:"handleId"`
	Epoch    uint64 `json:"epoch"`
	ThreadID string `json:"threadId"`
}

type TurnRef struct {
	SessionRef
	TurnID string `json:"turnId,omitempty"`
}

type SendSpec struct {
	SessionRef
	Text       string   `json:"text"`
	ImagePaths []string `json:"imagePaths,omitempty"`
}

type AnswerSpec struct {
	TurnRef
	NativeID        json.RawMessage     `json:"nativeId"`
	Decision        string              `json:"decision,omitempty"`
	Answers         map[string][]string `json:"answers,omitempty"`
	AllowPersistent bool                `json:"allow_persistent,omitempty"`
}

type SessionSnapshot struct {
	Sequence uint64 `json:"sequence,omitempty"` // Last native event at the time of the snapshot.
	SessionRef
	// Driver-local activity, independent of Hub/Node clock skew.
	ActiveTools    int            `json:"activeTools,omitempty"`
	RecentProgress bool           `json:"recentProgress,omitempty"`
	ActiveTurn     *TurnRef       `json:"activeTurn,omitempty"`
	Pending        []PendingInput `json:"pending,omitempty"`
	RunInfo        RunInfo        `json:"runInfo"`
	Closed         bool           `json:"closed"`
}

type RunInfo struct {
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	ServiceTier     string `json:"serviceTier,omitempty"`
	ModelProvider   string `json:"modelProvider,omitempty"`
}

type TokenCounts struct {
	InputTokens           int64 `json:"inputTokens"`
	CachedInputTokens     int64 `json:"cachedInputTokens"`
	CacheWriteInputTokens int64 `json:"cacheWriteInputTokens"`
	OutputTokens          int64 `json:"outputTokens"`
	ReasoningOutputTokens int64 `json:"reasoningOutputTokens"`
	TotalTokens           int64 `json:"totalTokens"`
}

type Usage struct {
	AutoCompactWindow  int         `json:"autoCompactWindow,omitempty"`
	ContextUsedTokens  *int64      `json:"contextUsedTokens,omitempty"`
	Last               TokenCounts `json:"last"`
	Total              TokenCounts `json:"total"`
	ModelContextWindow *int64      `json:"modelContextWindow,omitempty"`
}

type EventHeader struct {
	TurnRef
	Sequence uint64 `json:"sequence"` // Monotonic within one driver epoch.
}

func (h EventHeader) Header() EventHeader { return h }

type EngineEvent interface {
	Header() EventHeader
	engineKind() string
}

type Ready struct {
	EventHeader     `json:"-"`
	RunInfo         RunInfo    `json:"runInfo"`
	AvailableModels []ModelOpt `json:"availableModels,omitempty"`
}

type Delta struct {
	EventHeader `json:"-"`
	ItemID      string `json:"itemId"`
	Text        string `json:"text"`
}

type ToolActivity struct {
	EventHeader `json:"-"`
	ItemID      string          `json:"itemId"`
	Type        string          `json:"type"`
	Phase       string          `json:"phase"`
	Item        json.RawMessage `json:"item"`
}

type PlanStep struct {
	Title  string `json:"title"`
	Status string `json:"status"`
}

type PlanUpdate struct {
	EventHeader `json:"-"`
	Steps       []PlanStep `json:"steps"`
	Summary     string     `json:"summary,omitempty"`
}

// NormalizePlanStatus maps engine-native step statuses to the canonical set:
// pending | in_progress | completed | failed | skipped.
func NormalizePlanStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "complete", "done", "finished", "success", "succeeded":
		return "completed"
	case "in_progress", "in-progress", "inprogress", "active", "running", "working", "started":
		return "in_progress"
	case "failed", "fail", "error", "errored", "cancelled", "canceled":
		return "failed"
	case "skipped", "skip", "omitted":
		return "skipped"
	default:
		return "pending"
	}
}

func clonePlanSteps(steps []PlanStep) []PlanStep {
	if len(steps) == 0 {
		return nil
	}
	out := make([]PlanStep, 0, len(steps))
	for _, st := range steps {
		title := strings.TrimSpace(st.Title)
		if title == "" {
			continue
		}
		out = append(out, PlanStep{
			Title:  title,
			Status: NormalizePlanStatus(st.Status),
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

type InputRequest struct {
	EventHeader `json:"-"`
	InputDetails
	Phase string `json:"phase"` // "requested" or "resolved" for the same native ID.
}

// Snapshots carry request provenance even when serialized independently
// of the discriminated event envelope.
type PendingInput struct {
	EventHeader `json:"header"`
	InputDetails
}

type InputDetails struct {
	NativeID json.RawMessage `json:"nativeId"`
	Method   string          `json:"method"`
	Params   json.RawMessage `json:"params"`
}

// TurnCompleted.Usage is nil when the server supplied no usage for this turn.
type TurnCompleted struct {
	EventHeader `json:"-"`
	Status      string          `json:"status"`
	RunInfo     RunInfo         `json:"runInfo"`
	Usage       *Usage          `json:"usage"`
	Error       json.RawMessage `json:"error,omitempty"`
	FinalText   string          `json:"finalText,omitempty"` // Final assistant answer for this turn.
}

type Fault struct {
	EventHeader `json:"-"`
	Code        string `json:"code"`
	Message     string `json:"message"`
}

func (Ready) engineKind() string         { return "ready" }
func (Delta) engineKind() string         { return "delta" }
func (ToolActivity) engineKind() string  { return "toolActivity" }
func (PlanUpdate) engineKind() string    { return "planUpdate" }
func (InputRequest) engineKind() string  { return "inputRequest" }
func (TurnCompleted) engineKind() string { return "turnCompleted" }
func (Fault) engineKind() string         { return "fault" }

type engineEnvelope struct {
	SchemaVersion int             `json:"schemaVersion"`
	Kind          string          `json:"kind"`
	Header        *EventHeader    `json:"header"`
	Payload       json.RawMessage `json:"payload"`
}

func MarshalEngineEvent(event EngineEvent) ([]byte, error) {
	if event == nil {
		return nil, errors.New("nil engine event")
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	if string(payload) == "null" {
		return nil, errors.New("nil engine payload")
	}
	h := event.Header()
	return json.Marshal(engineEnvelope{1, event.engineKind(), &h, payload})
}

func UnmarshalEngineEvent(data []byte) (EngineEvent, error) {
	var e engineEnvelope
	if err := json.Unmarshal(data, &e); err != nil {
		return nil, err
	}
	if e.SchemaVersion != 1 || e.Header == nil || len(e.Payload) == 0 || e.Payload[0] != '{' {
		return nil, errors.New("invalid engine event envelope or schemaVersion")
	}
	var v EngineEvent
	switch e.Kind {
	case "ready":
		v = &Ready{EventHeader: *e.Header}
	case "delta":
		v = &Delta{EventHeader: *e.Header}
	case "toolActivity":
		v = &ToolActivity{EventHeader: *e.Header}
	case "planUpdate":
		v = &PlanUpdate{EventHeader: *e.Header}
	case "inputRequest":
		v = &InputRequest{EventHeader: *e.Header}
	case "turnCompleted":
		v = &TurnCompleted{EventHeader: *e.Header}
	case "fault":
		v = &Fault{EventHeader: *e.Header}
	default:
		return nil, fmt.Errorf("unknown engine event kind %q", e.Kind)
	}
	if err := json.Unmarshal(e.Payload, v); err != nil {
		return nil, err
	}
	if req, ok := v.(*InputRequest); ok && !validRPCID(req.NativeID) {
		return nil, errors.New("invalid native request ID")
	}
	return v, nil
}

func isPlanToolName(name string) bool {
	s := strings.ToLower(strings.TrimSpace(name))
	if idx := strings.LastIndexAny(s, ":/ ."); idx >= 0 {
		s = s[idx+1:]
	}
	switch s {
	case "update_steps", "update_plan", "todowrite", "todo_write", "todo_list", "todolist", "plan":
		return true
	}
	return false
}

func parsePlanStepList(raw json.RawMessage) []PlanStep {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	// Handle JSON-encoded string arrays (e.g. agy compact log args or tool arguments).
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil
		}
		raw = json.RawMessage(strings.TrimSpace(s))
		if len(raw) == 0 {
			return nil
		}
	}
	if raw[0] != '[' {
		return nil
	}
	var entries []struct {
		Title       string `json:"title"`
		Content     string `json:"content"`
		Step        string `json:"step"`
		Description string `json:"description"`
		Text        string `json:"text"`
		Status      string `json:"status"`
	}
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	steps := make([]PlanStep, 0, len(entries))
	for _, item := range entries {
		title := ""
		for _, candidate := range []string{item.Title, item.Content, item.Step, item.Description, item.Text} {
			if s := strings.TrimSpace(candidate); s != "" {
				title = s
				break
			}
		}
		if title == "" {
			continue
		}
		steps = append(steps, PlanStep{
			Title:  title,
			Status: NormalizePlanStatus(item.Status),
		})
	}
	if len(steps) == 0 {
		return nil
	}
	return steps
}

func parsePlanPayload(raw json.RawMessage) ([]PlanStep, string) {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return nil, ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, ""
		}
		raw = json.RawMessage(strings.TrimSpace(s))
		if len(raw) == 0 {
			return nil, ""
		}
	}
	if raw[0] == '[' {
		return parsePlanStepList(raw), ""
	}
	if raw[0] != '{' {
		return nil, ""
	}
	var obj struct {
		Steps       json.RawMessage `json:"steps"`
		Plan        json.RawMessage `json:"plan"`
		Entries     json.RawMessage `json:"entries"`
		Todos       json.RawMessage `json:"todos"`
		Items       json.RawMessage `json:"items"`
		Summary     string          `json:"summary"`
		Explanation string          `json:"explanation"`
		RawInput    json.RawMessage `json:"rawInput"`
		Args        json.RawMessage `json:"args"`
		Arguments   json.RawMessage `json:"arguments"`
		Input       json.RawMessage `json:"input"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return nil, ""
	}
	summary := firstNonEmpty(strings.TrimSpace(obj.Summary), strings.TrimSpace(obj.Explanation))
	for _, list := range []json.RawMessage{obj.Steps, obj.Plan, obj.Entries, obj.Todos, obj.Items} {
		if steps := parsePlanStepList(list); len(steps) > 0 {
			return steps, summary
		}
	}
	for _, nested := range []json.RawMessage{obj.RawInput, obj.Args, obj.Arguments, obj.Input} {
		if steps, nestedSummary := parsePlanPayload(nested); len(steps) > 0 {
			return steps, firstNonEmpty(summary, nestedSummary)
		}
	}
	return nil, ""
}
