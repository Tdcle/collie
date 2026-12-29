package collie

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestWorkflowSettingsNormalizationAndPersistence(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)

	getSettings := func() map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		f.hub.superSettings(rec, httptest.NewRequest("GET", "/api/super/settings", nil))
		if rec.Code != 200 {
			t.Fatalf("GET /api/super/settings = %d %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode GET settings: %v", err)
		}
		return out["settings"].(map[string]any)
	}
	putSettings := func(payload map[string]any) map[string]any {
		t.Helper()
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal PUT payload: %v", err)
		}
		rec := httptest.NewRecorder()
		f.hub.superSaveSettings(rec, httptest.NewRequest("PUT", "/api/super/settings", bytes.NewReader(b)))
		if rec.Code != 200 {
			t.Fatalf("PUT /api/super/settings = %d %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode PUT settings: %v", err)
		}
		return out
	}
	decodeWF := func(settings map[string]any) WorkflowConfig {
		t.Helper()
		raw, err := json.Marshal(settings["workflow"])
		if err != nil {
			t.Fatalf("marshal workflow: %v", err)
		}
		var wf WorkflowConfig
		if err := json.Unmarshal(raw, &wf); err != nil {
			t.Fatalf("unmarshal workflow: %v", err)
		}
		return wf
	}

	// 1. Fresh fixture defaults to mode="fast" and all 5 steps="fast".
	initial := getSettings()
	wantFast := defaultWorkflowConfig()
	if got := decodeWF(initial); got != wantFast {
		t.Fatalf("initial workflow = %+v, want %+v", got, wantFast)
	}
	origKind := initial["router_kind"]
	origCwd := initial["worker_cwd"]
	origNotify := initial["notify_level"]

	// 2. PUT workflow-only mode="rigorous" aligns all 5 steps, sets restarted=false, preserves other fields.
	res := putSettings(map[string]any{
		"settings": map[string]any{
			"workflow": map[string]any{"mode": "rigorous"},
		},
	})
	if res["restarted"] != false {
		t.Fatalf("workflow save restarted = %v, want false", res["restarted"])
	}
	afterRig := res["settings"].(map[string]any)
	wantRig := WorkflowConfig{
		Mode: WorkflowRigorous,
		Steps: WorkflowSteps{
			PlanFirst:    WorkflowRigorous,
			SplitRoles:   WorkflowRigorous,
			FullTest:     WorkflowRigorous,
			ReleaseSmoke: WorkflowRigorous,
			ChromeQA:     WorkflowRigorous,
		},
	}
	if got := decodeWF(afterRig); got != wantRig {
		t.Fatalf("rigorous workflow = %+v, want %+v", got, wantRig)
	}
	if afterRig["router_kind"] != origKind || afterRig["worker_cwd"] != origCwd || afterRig["notify_level"] != origNotify {
		t.Fatalf("workflow-only PUT clobbered settings: got %+v", afterRig)
	}

	// 3. Mixed steps with mode="rigorous" normalize to mode="custom" keeping steps.
	res = putSettings(map[string]any{
		"settings": map[string]any{
			"workflow": map[string]any{
				"mode": "rigorous",
				"steps": map[string]any{
					"plan_first":    "rigorous",
					"split_roles":   "fast",
					"full_test":     "rigorous",
					"release_smoke": "fast",
					"chrome_qa":     "fast",
				},
			},
		},
	})
	wantCustom := WorkflowConfig{
		Mode: WorkflowCustom,
		Steps: WorkflowSteps{
			PlanFirst:    WorkflowRigorous,
			SplitRoles:   WorkflowFast,
			FullTest:     WorkflowRigorous,
			ReleaseSmoke: WorkflowFast,
			ChromeQA:     WorkflowFast,
		},
	}
	if got := decodeWF(res["settings"].(map[string]any)); got != wantCustom {
		t.Fatalf("mixed workflow = %+v, want %+v", got, wantCustom)
	}

	// 4. mode="custom" with uniform fast/rigorous normalizes back to fast/rigorous.
	res = putSettings(map[string]any{
		"settings": map[string]any{
			"workflow": map[string]any{
				"mode": "custom",
				"steps": map[string]any{
					"plan_first":    "fast",
					"split_roles":   "fast",
					"full_test":     "fast",
					"release_smoke": "fast",
					"chrome_qa":     "fast",
				},
			},
		},
	})
	if got := decodeWF(res["settings"].(map[string]any)); got != wantFast {
		t.Fatalf("uniform fast custom workflow = %+v, want %+v", got, wantFast)
	}

	res = putSettings(map[string]any{
		"settings": map[string]any{
			"workflow": map[string]any{
				"mode": "custom",
				"steps": map[string]any{
					"plan_first":    "rigorous",
					"split_roles":   "rigorous",
					"full_test":     "rigorous",
					"release_smoke": "rigorous",
					"chrome_qa":     "rigorous",
				},
			},
		},
	})
	if got := decodeWF(res["settings"].(map[string]any)); got != wantRig {
		t.Fatalf("uniform rigorous custom workflow = %+v, want %+v", got, wantRig)
	}

	// 5. mode="fast" with uniform all-rigorous steps aligns all 5 to fast.
	res = putSettings(map[string]any{
		"settings": map[string]any{
			"workflow": map[string]any{
				"mode": "fast",
				"steps": map[string]any{
					"plan_first":    "rigorous",
					"split_roles":   "rigorous",
					"full_test":     "rigorous",
					"release_smoke": "rigorous",
					"chrome_qa":     "rigorous",
				},
			},
		},
	})
	if got := decodeWF(res["settings"].(map[string]any)); got != wantFast {
		t.Fatalf("mode=fast alignment = %+v, want %+v", got, wantFast)
	}

	// 6. Legacy full-settings POST omitting workflow preserves existing workflow.
	putSettings(map[string]any{
		"settings": map[string]any{"workflow": wantCustom},
	})
	legacyFull := getSettings()
	delete(legacyFull, "workflow")
	res = putSettings(map[string]any{"settings": legacyFull})
	if got := decodeWF(res["settings"].(map[string]any)); !reflect.DeepEqual(got, wantCustom) {
		t.Fatalf("legacy POST without workflow = %+v, want preserved %+v", got, wantCustom)
	}

	// 7. SQLite persistence across reload.
	reloaded, err := loadState(f.sp.db, f.hub.home)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	if reloaded.Settings.Workflow != wantCustom {
		t.Fatalf("reloaded workflow = %+v, want %+v", reloaded.Settings.Workflow, wantCustom)
	}

	// 8. Legacy SQLite kv["settings"] JSON without "workflow" safely loads as all "fast".
	legacyJSON := `{"router_kind":"codex","worker_kind":"codex","worker_cwd":"~","notify_level":"normal"}`
	if _, err := f.sp.db.Exec(`INSERT OR REPLACE INTO kv(k, v) VALUES ('settings', ?)`, legacyJSON); err != nil {
		t.Fatalf("write legacy settings kv: %v", err)
	}
	legacyLoaded, err := loadState(f.sp.db, f.hub.home)
	if err != nil {
		t.Fatalf("loadState(legacy): %v", err)
	}
	if legacyLoaded.Settings.Workflow != wantFast {
		t.Fatalf("legacy loaded workflow = %+v, want %+v", legacyLoaded.Settings.Workflow, wantFast)
	}
}

func TestSuperSayWorkflowTriggerInjection(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)

	setWorkflow := func(wf map[string]any) {
		t.Helper()
		b, err := json.Marshal(map[string]any{"settings": map[string]any{"workflow": wf}})
		if err != nil {
			t.Fatalf("marshal workflow: %v", err)
		}
		rec := httptest.NewRecorder()
		f.hub.superSaveSettings(rec, httptest.NewRequest("PUT", "/api/super/settings", bytes.NewReader(b)))
		if rec.Code != 200 {
			t.Fatalf("PUT workflow = %d %s", rec.Code, rec.Body.String())
		}
	}

	checkSay := func(rawText, wantHeader string) {
		t.Helper()
		f.post(t, "say", map[string]string{"text": rawText}, 200)
		entry := f.sp.st.Entries[len(f.sp.st.Entries)-1]
		trig := f.sp.st.Triggers[len(f.sp.st.Triggers)-1]
		if entry.Text != rawText || strings.Contains(entry.Text, "[Workflow:") {
			t.Fatalf("user Entry.Text polluted: %q (want %q)", entry.Text, rawText)
		}
		wantPrefix := wantHeader + "\n" + rawText
		if !strings.HasPrefix(trig.Text, wantPrefix) {
			t.Fatalf("Trigger.Text = %q, want prefix %q", trig.Text, wantPrefix)
		}
	}

	// Default fast
	checkSay("快速修一下样式", "[Workflow: fast]")

	// Switch to rigorous without restart
	setWorkflow(map[string]any{"mode": "rigorous"})
	checkSay("重构状态机并跑全量", "[Workflow: rigorous]")

	// Switch to custom
	setWorkflow(map[string]any{
		"mode": "custom",
		"steps": map[string]any{
			"plan_first":    "rigorous",
			"split_roles":   "fast",
			"full_test":     "rigorous",
			"release_smoke": "fast",
			"chrome_qa":     "fast",
		},
	})
	checkSay("先出方案并补全测试", "[Workflow: custom | rigorous=plan_first,full_test | fast=split_roles,release_smoke,chrome_qa]")
}
