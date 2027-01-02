package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTimeBudgetTimeoutNotMisclassifiedAs402OrQuota(t *testing.T) {
	t.Parallel()
	timeBudgets := []string{
		"time budget exhausted",
		"deadline budget exceeded",
		"timeout budget exhausted",
		"request time budget: limit exceeded",
		"time budget: limit reached",
		"wall-clock budget expired",
		"请求时间预算已耗尽",
		"超时预算用完",
	}
	for _, msg := range timeBudgets {
		if !isTimeBudgetTimeoutError(msg) {
			t.Errorf("isTimeBudgetTimeoutError(%q) = false, want true", msg)
		}
		if isHardBudgetOr402Error(msg) {
			t.Errorf("isHardBudgetOr402Error(%q) = true, want false", msg)
		}
		if startupQuotaExhausted(msg) {
			t.Errorf("startupQuotaExhausted(%q) = true, want false", msg)
		}
		if got := classifyWorkerAPIError(msg); got.Message == "" || !got.Retryable {
			t.Errorf("classifyWorkerAPIError(%q) = %+v, want retryable", msg, got)
		}
		if got := classifyRouterTurnError(msg); got != routerErrServerTransient {
			t.Errorf("classifyRouterTurnError(%q) = %v, want routerErrServerTransient", msg, got)
		}
		if got := classifyRouterErrorCode(msg); got != "network" {
			t.Errorf("classifyRouterErrorCode(%q) = %q, want network", msg, got)
		}
		if got := classifyEngineFailure("turn_failed", msg); got != FailureTransportLost {
			t.Errorf("classifyEngineFailure(turn_failed, %q) = %q, want %q", msg, got, FailureTransportLost)
		}
		if got := classifyEngineFailure("open_rejected", msg); got != FailureTransportLost {
			t.Errorf("classifyEngineFailure(open_rejected, %q) = %q, want %q", msg, got, FailureTransportLost)
		}
		if isDreamNonRetryableFailure("turn_failed", msg) {
			t.Errorf("isDreamNonRetryableFailure(%q) = true, want false", msg)
		}
		if cause, _ := detectACPDisguisedError(msg); cause != "" {
			t.Errorf("detectACPDisguisedError(%q) = %q, want empty", msg, cause)
		}
	}

	// Explicit HTTP 402 paired with time-budget text must still classify as hard 402/quota.
	combined := "HTTP 402 Payment Required: time budget exhausted"
	if !isHardBudgetOr402Error(combined) || !startupQuotaExhausted(combined) {
		t.Fatalf("combined 402+time-budget must stay hard 402/quota: %q", combined)
	}
	if got := classifyWorkerAPIError(combined); got.Retryable {
		t.Fatalf("combined 402+time-budget must be non-retryable: %+v", got)
	}
	if got := classifyEngineFailure("turn_failed", combined); got != FailureQuotaExceeded {
		t.Fatalf("classifyEngineFailure(combined) = %q, want %q", got, FailureQuotaExceeded)
	}
	if got := classifyRouterTurnError(combined); got != routerErrPermanent {
		t.Fatalf("classifyRouterTurnError(combined) = %v, want routerErrPermanent", got)
	}
	if !isDreamNonRetryableFailure("turn_failed", combined) {
		t.Fatalf("isDreamNonRetryableFailure(combined) = false, want true")
	}
	if cause, corrupt := detectACPDisguisedError(combined); cause == "" || corrupt {
		t.Fatalf("detectACPDisguisedError(combined) = (%q, %v), want disguised non-corrupt", cause, corrupt)
	}

	// Real billing/account budget errors stay hard 402/quota.
	for _, msg := range []string{"billing budget exhausted", "cost budget limit exceeded", "Your monthly budget has been depleted"} {
		if !isHardBudgetOr402Error(msg) || isTimeBudgetTimeoutError(msg) {
			t.Errorf("real budget %q misclassified: hard=%v time=%v", msg, isHardBudgetOr402Error(msg), isTimeBudgetTimeoutError(msg))
		}
	}
}

func TestHardBudgetOr402WordBoundaries(t *testing.T) {
	t.Parallel()
	negatives := []string{
		"myerror: 402",
		"xhttp 402",
		"substatus: 402",
		"HTTP 4020",
		"listening on port 402",
		"budget remaining 50%",
	}
	for _, msg := range negatives {
		if isHardBudgetOr402Error(msg) {
			t.Errorf("false positive isHardBudgetOr402Error(%q)", msg)
		}
		if cause, _ := detectACPDisguisedError(msg); cause != "" {
			t.Errorf("false positive detectACPDisguisedError(%q) = %q", msg, cause)
		}
	}

	positives := []string{
		"API Error: 402",
		"upstream failed (code 402)",
		"402: budget exceeded",
		"预算已耗尽",
		"insufficient_budget",
	}
	for _, msg := range positives {
		if !isHardBudgetOr402Error(msg) {
			t.Errorf("missed isHardBudgetOr402Error(%q)", msg)
		}
		if cause, corrupt := detectACPDisguisedError(msg); cause == "" || corrupt {
			t.Errorf("missed detectACPDisguisedError(%q) -> (%q, %v)", msg, cause, corrupt)
		}
	}
}

func TestSensitiveContentRefusalStopLoss(t *testing.T) {
	t.Parallel()
	refusals := []string{
		"InputTextSensitiveContentDetected",
		"OutputTextSensitiveContentDetected",
		"InputImageSensitiveContentDetected",
		"OutputImageSensitiveContentDetected",
		"PROHIBITED_CONTENT",
		"output blocked by content filtering policy",
		"The request failed because the input text may contain sensitive information.",
	}
	for _, msg := range refusals {
		if !isWorkerContentBlockedError(msg) {
			t.Errorf("isWorkerContentBlockedError(%q) = false, want true", msg)
		}
		if got := classifyWorkerAPIError(msg); got.Message == "" || got.Retryable {
			t.Errorf("classifyWorkerAPIError(%q) = %+v, want non-retryable", msg, got)
		}
		if got := classifyRouterTurnError(msg); got != routerErrPermanent {
			t.Errorf("classifyRouterTurnError(%q) = %v, want routerErrPermanent", msg, got)
		}
		if notice := formatRouterErrorNotice(msg, routerErrPermanent, 0); !strings.Contains(notice, "拒绝") {
			t.Errorf("formatRouterErrorNotice(%q) = %q, want refusal hint", msg, notice)
		}
		if !isDreamNonRetryableFailure("turn_failed", msg) {
			t.Errorf("isDreamNonRetryableFailure(%q) = false, want true", msg)
		}
		if cause, corrupt := detectACPDisguisedError(msg); cause == "" || corrupt {
			t.Errorf("detectACPDisguisedError(%q) = (%q, %v), want disguised non-corrupt", msg, cause, corrupt)
		}
	}

	// Narrative prose discussing moderation must not trigger ACP disguised refusal banners.
	for _, prose := range []string{
		"We added handling for InputTextSensitiveContentDetected and PROHIBITED_CONTENT in the classifier.",
		"The docs explain why an output blocked by content filtering policy stops retries.",
	} {
		if isContentBlockErrorBanner(prose) {
			t.Errorf("false positive isContentBlockErrorBanner(%q)", prose)
		}
		if cause, _ := detectACPDisguisedError(prose); cause != "" {
			t.Errorf("false positive detectACPDisguisedError(%q) = %q", prose, cause)
		}
	}

	// routerSettled stop-loss: sensitive refusal must stop retries even after an interim reply,
	// and must not re-queue the rejected prompt into routerBlocked.
	_, sp := newTestServerEnv(t)
	sp.st.Settings.RouterKind = "agy"
	re := &routerEngineState{Kind: "agy", HandleID: "native-refusal", SessionID: "s-refusal", LastError: "InputTextSensitiveContentDetected"}
	sp.routerEngine = re
	sp.routerRetryWaits = []time.Duration{time.Hour}
	sp.routerAskedAt = time.Now()
	tr := &Trigger{ID: "tr-refusal", Source: "chat", Thread: mainThread, Text: "blocked prompt", Status: "delivered"}
	sp.lastRouter = []*Trigger{tr}
	sp.addEntryLocked("collie", mainThread, "interim ack", "", "")
	before := len(sp.st.Entries)
	sp.routerSettled(t.Context(), re.liveView().Pane)
	if sp.routerRetrying || sp.routerRetryTimer != nil || sp.routerBlocked != nil {
		t.Fatalf("expected immediate stop-loss without retry or routerBlocked: retrying=%v blocked=%v", sp.routerRetrying, sp.routerBlocked)
	}
	if len(sp.st.Entries) != before+1 || !strings.Contains(sp.st.Entries[before].Text, "拒绝") {
		t.Fatalf("expected refusal error notice, got entries=%+v", sp.st.Entries[before:])
	}
}

func TestEngineChatToolReentryClearsStaleErrorAndOutput(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	w := seedEngineTestWorker(t, sp, "w-reentry", "h-reentry", "t-reentry", "a-reentry")
	ref := w.engineRef()
	seq := uint64(1)
	insert := func(phase, itemJSON string) {
		ev := ToolActivity{
			EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: ref, TurnID: "turn-1"}, Sequence: seq},
			ItemID:      "shared-call",
			Type:        "commandExecution",
			Phase:       phase,
			Item:        json.RawMessage(itemJSON),
		}
		raw, err := MarshalEngineEvent(ev)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sp.ledger.consumeEnginePage(*w, EngineEventPage{
			Records:    []EngineRecord{{Cursor: seq, Event: raw}},
			NextCursor: seq,
		}, SessionSnapshot{SessionRef: ref, Sequence: seq}); err != nil {
			t.Fatal(err)
		}
		seq++
	}

	var c engineChat
	insert("failed", `{"command":"false","aggregatedOutput":"boom"}`)
	if err := c.load(sp.readDB(), *w); err != nil {
		t.Fatal(err)
	}
	m := c.items["tool/shared-call"]
	if m == nil || !m.Error || m.Output != "boom" {
		t.Fatalf("expected failed tool state before reentry, got %+v", m)
	}

	// Reenter with "started" in the same turn -> clear stale Error and Output.
	insert("started", `{"command":"echo retry1"}`)
	if err := c.load(sp.readDB(), *w); err != nil {
		t.Fatal(err)
	}
	if m.Error || m.Output != "" {
		t.Fatalf("expected started reentry to clear Error/Output, got %+v", m)
	}

	// Fail again, then reenter with "updated" -> clear stale Error and Output.
	insert("failed", `{"command":"false","aggregatedOutput":"boom2"}`)
	if err := c.load(sp.readDB(), *w); err != nil {
		t.Fatal(err)
	}
	if !m.Error || m.Output != "boom2" {
		t.Fatalf("expected second failed state, got %+v", m)
	}
	insert("updated", `{"command":"echo retry2"}`)
	if err := c.load(sp.readDB(), *w); err != nil {
		t.Fatal(err)
	}
	if m.Error || m.Output != "" {
		t.Fatalf("expected updated reentry to clear Error/Output, got %+v", m)
	}
}

func TestModelCapabilityEffortClamping(t *testing.T) {
	t.Parallel()

	// 1. alignEffortToChoices downgrade and clear
	if got := alignEffortToChoices([]string{"low", "medium", "high"}, "max"); got != "high" {
		t.Fatalf("alignEffortToChoices(max -> [low,medium,high]) = %q, want high", got)
	}
	if got := alignEffortToChoices([]string{"minimal"}, "low"); got != "minimal" {
		t.Fatalf("alignEffortToChoices(low -> [minimal]) = %q, want minimal", got)
	}
	if got := alignEffortToChoices([]string{"high"}, "low"); got != "" {
		t.Fatalf("alignEffortToChoices(low -> [high]) = %q, want empty", got)
	}

	// 2. modelAllowedEfforts semantics
	codexInfo := &ModelInfo{
		Kind:    "codex",
		Default: "gpt-5.4",
		Efforts: []string{"low", "medium", "high", "xhigh"},
		Models: []ModelOpt{
			{ID: "gpt-5.4", Efforts: []string{"low", "medium", "high"}},
			{ID: "gpt-no-effort", Efforts: []string{}},
			{ID: "gpt-undeclared"},
		},
	}
	if ch, ok := modelAllowedEfforts("gpt-5.4", codexInfo); !ok || !slices.Equal(ch, []string{"low", "medium", "high"}) {
		t.Fatalf("gpt-5.4 allowed = (%v, %v)", ch, ok)
	}
	if got := clampModelEffort("codex", "gpt-5.4", "max", codexInfo); got != "high" {
		t.Fatalf("clampModelEffort(gpt-5.4, max) = %q, want high", got)
	}
	if ch, ok := modelAllowedEfforts("gpt-no-effort", codexInfo); !ok || len(ch) != 0 {
		t.Fatalf("gpt-no-effort allowed = (%v, %v), want ([], true)", ch, ok)
	}
	if got := clampModelEffort("codex", "gpt-no-effort", "high", codexInfo); got != "" {
		t.Fatalf("clampModelEffort(gpt-no-effort, high) = %q, want empty", got)
	}
	// Model with nil Efforts falls through to catalog-level Efforts.
	if got := clampModelEffort("codex", "gpt-undeclared", "max", codexInfo); got != "xhigh" {
		t.Fatalf("clampModelEffort(gpt-undeclared, max) = %q, want xhigh", got)
	}

	// 3. Empty/failed probe protection: never treat empty ModelInfo as effort-unsupported.
	for _, empty := range []*ModelInfo{nil, {Kind: "codex"}, {Kind: "codex", Models: []ModelOpt{}, Efforts: []string{}}} {
		if ch, ok := modelAllowedEfforts("gpt-5.4", empty); ok || ch != nil {
			t.Fatalf("empty probe %+v must be undeclared, got (%v, %v)", empty, ch, ok)
		}
		if got := clampModelEffort("codex", "gpt-5.4", "xhigh", empty); got != "xhigh" {
			t.Fatalf("empty probe %+v must preserve effort, got %q", empty, got)
		}
	}
	// Undeclared catalog (Efforts == nil) with undeclared model preserves effort.
	undeclaredInfo := &ModelInfo{Kind: "claude", Models: []ModelOpt{{ID: "custom-model"}}}
	if ch, ok := modelAllowedEfforts("custom-model", undeclaredInfo); ok || ch != nil {
		t.Fatalf("undeclared model info must return (nil, false), got (%v, %v)", ch, ok)
	}
	if got := clampModelEffort("claude", "custom-model", "high", undeclaredInfo); got != "high" {
		t.Fatalf("undeclared model must preserve effort, got %q", got)
	}

	// 4. agy base-family recovery, suffixed/orchestrator rejection, default-model fallback.
	agyInfo := &ModelInfo{
		Kind:    "agy",
		Default: "gemini-4-neon-medium",
		Efforts: []string{"low", "medium", "high"},
		Models: []ModelOpt{
			{ID: "gemini-4-neon-medium", Efforts: []string{}},
			{ID: "gemini-4-carbon-low"},
			{ID: "gemini-4-carbon-medium"},
			{ID: "gemini-4-carbon-high"},
		},
	}
	// Default model "" whose catalog entry has [] falls back to info.Efforts instead of clearing.
	if ch, ok := modelAllowedEfforts("", agyInfo); !ok || !slices.Equal(ch, []string{"low", "medium", "high"}) {
		t.Fatalf("agy default fallback = (%v, %v), want ([low medium high], true)", ch, ok)
	}
	if got := clampModelEffort("agy", "", "max", agyInfo); got != "high" {
		t.Fatalf("agy default clamp(max) = %q, want high", got)
	}
	// Base family recovers efforts from suffixed siblings.
	if ch, ok := modelAllowedEfforts("gemini-4-carbon", agyInfo); !ok || !slices.Equal(ch, []string{"low", "medium", "high"}) {
		t.Fatalf("agy base family = (%v, %v), want ([low medium high], true)", ch, ok)
	}
	if got := clampModelEffort("agy", "gemini-4-carbon", "xhigh", agyInfo); got != "high" {
		t.Fatalf("agy base family clamp(xhigh) = %q, want high", got)
	}
	// Suffixed and orchestrator IDs drop independent effort.
	if got := clampModelEffort("agy", "gemini-4-carbon-high", "low", agyInfo); got != "" {
		t.Fatalf("agy suffixed clamp = %q, want empty", got)
	}
	if got := clampModelEffort("agy", "orchestrator-neon", "high", agyInfo); got != "" {
		t.Fatalf("agy orchestrator clamp = %q, want empty", got)
	}
	// Live ACP catalog with Efforts: nil and Default set recovers family efforts from sibling entries.
	agyLiveACP := &ModelInfo{
		Kind:    "agy",
		Default: "gemini-4-neon",
		Models: []ModelOpt{
			{ID: "gemini-4-neon-low"},
			{ID: "gemini-4-neon-medium"},
			{ID: "gemini-4-neon-high"},
		},
	}
	if got := clampModelEffort("agy", "", "xhigh", agyLiveACP); got != "high" {
		t.Fatalf("agy live ACP default clamp(xhigh) = %q, want high", got)
	}
	// Default == "" and Efforts == nil stays undeclared (preserves effort).
	agyNoDef := &ModelInfo{Kind: "agy", Models: []ModelOpt{{ID: "gemini-4-carbon-high"}}}
	if ch, ok := modelAllowedEfforts("", agyNoDef); ok || ch != nil {
		t.Fatalf("agy with empty Default and nil Efforts must be undeclared, got (%v, %v)", ch, ok)
	}
	if got := clampModelEffort("agy", "", "high", agyNoDef); got != "high" {
		t.Fatalf("agy with empty Default and nil Efforts must preserve effort, got %q", got)
	}

	// 5. POST /api/super/settings clamps RouterEffort and WorkerEffort, and routerArgsLocked clamps launch flags.
	f := newRuntimeFixture(t)
	f.machine.Agents = []string{"codex"}
	f.machine.EngineCaps = []string{identityCap, engineCapability}
	f.hub.cacheMachineModels("hub\x00codex", codexInfo)
	f.hub.cacheMachineModels("win\x00codex", codexInfo)
	f.hub.dispatchModels = func(_ context.Context, _, kind string) (*ModelInfo, error) {
		if kind == "codex" {
			return codexInfo, nil
		}
		return nil, nil
	}

	saveBody := map[string]any{
		"settings": map[string]any{
			"router_kind":   "codex",
			"router_model":  "gpt-5.4",
			"router_effort": "max",
			"worker_kind":   "codex",
			"worker_machine": "win",
			"worker_model":  "gpt-no-effort",
			"worker_effort": "high",
		},
		"restart": false,
	}
	raw, _ := json.Marshal(saveBody)
	rec := httptest.NewRecorder()
	f.hub.superSaveSettings(rec, httptest.NewRequest(http.MethodPost, "/api/super/settings", bytes.NewReader(raw)))
	if rec.Code != 200 {
		t.Fatalf("superSaveSettings status=%d body=%s", rec.Code, rec.Body.String())
	}
	st := f.sp.settings()
	if st.RouterEffort != "high" {
		t.Fatalf("expected RouterEffort clamped max -> high, got %q", st.RouterEffort)
	}
	if st.WorkerEffort != "" {
		t.Fatalf("expected WorkerEffort cleared on gpt-no-effort, got %q", st.WorkerEffort)
	}

	// routerArgsLocked clamps even if in-memory settings hold an unsupported tier.
	f.sp.mu.Lock()
	f.sp.st.Settings.RouterEffort = "max"
	args := f.sp.routerArgsLocked()
	f.sp.mu.Unlock()
	if !strings.Contains(strings.Join(args, " "), `model_reasoning_effort="high"`) {
		t.Fatalf("expected routerArgsLocked to clamp max -> high, got %v", args)
	}

	// 6. Worker spawn clamps inherited Settings.WorkerEffort, while rejecting explicit unsupported --effort.
	f.sp.mu.Lock()
	f.sp.st.Settings.WorkerKind = "codex"
	f.sp.st.Settings.WorkerModel = ""
	f.sp.st.Settings.WorkerEffort = "max"
	f.sp.mu.Unlock()

	res := f.post(t, "spawn", map[string]string{
		"machine": "win", "kind": "codex", "model": "gpt-5.4", "name": "clamped-wk", "task": "inherited clamp",
	}, 202)
	if res["actual_effort"] != "high" {
		t.Fatalf("expected inherited max clamped to high, got %#v", res)
	}
	a, err := f.sp.ledger.GetAttempt(res["attempt_id"].(string))
	if err != nil || a.Effort != "high" || a.ActualEffort != "high" {
		t.Fatalf("expected attempt Effort/ActualEffort clamped to high, got %+v err=%v", a, err)
	}
	if wk := f.sp.st.Workers["clamped-wk"]; wk == nil || wk.ActualEffort != "high" || wk.Run == nil || wk.Run[1] != "high" {
		t.Fatalf("expected worker ActualEffort/Run clamped to high, got %+v", wk)
	}

	// Explicit incompatible --effort must still be rejected.
	rej := f.post(t, "spawn", map[string]string{
		"machine": "win", "kind": "codex", "model": "gpt-5.4", "effort": "max", "name": "explicit-bad", "task": "should reject",
	}, 400)
	if !strings.Contains(rej["error"].(string), "unsupported") {
		t.Fatalf("expected explicit unsupported effort error, got %#v", rej)
	}
}
