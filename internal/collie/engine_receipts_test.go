package collie

import (
	"encoding/json"
	"net/url"
	"testing"
	"time"
)

func TestEngineUncertainClaim(t *testing.T) {
	t.Parallel()
	f := engineFixture(t, 16)
	db := f.node.receipts
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := db.Exec(q, args...); e != nil {
			t.Fatal(e)
		}
	}
	call := func(op string, body any, code int) []byte {
		t.Helper()
		b, _ := json.Marshal(body)
		c, v := f.node.engineOp(t.Context(), op, url.Values{"opID": {op}}, b)
		if c != code {
			t.Fatalf("%s: %d %s", op, c, v)
		}
		return v
	}
	spec := OpenSpec{WorkerID: "a", ThreadID: fixtureNativeThread, Cwd: t.TempDir()}
	// Lose the final write, retaining the pre-open reservation.
	exec("CREATE TRIGGER lose_ack BEFORE UPDATE ON engine_ops WHEN NEW.status=200 BEGIN SELECT raise(ABORT,'disk full'); END")
	call("open", spec, 503)
	exec("DROP TRIGGER lose_ack")
	call("open", spec, 503)
	exec("UPDATE engine_ops SET claimed_at=?", time.Now().Add(-106*time.Second).UnixMilli())
	var ref SessionRef
	if err := json.Unmarshal(call("open", spec, 200), &ref); err != nil || ref.Epoch != 1 {
		t.Fatal(ref, err)
	}
	send := SendSpec{SessionRef: ref, Text: "hello"}
	exec("CREATE TRIGGER lose_ack BEFORE UPDATE ON engine_ops WHEN NEW.status=200 BEGIN SELECT raise(ABORT,'disk full'); END")
	call("send", send, 503)
	exec("DROP TRIGGER lose_ack")
	// Simulate a crash immediately after claiming answer.
	answer := AnswerSpec{TurnRef: TurnRef{SessionRef: ref}}
	b, _ := json.Marshal(answer)
	var payload any
	json.Unmarshal(b, &payload)
	b, _ = json.Marshal(payload)
	exec("INSERT INTO engine_ops(op_id,digest,claimed_at,boot_id,result_state,session_ref) VALUES('answer',?,?,?,'claimed',?)", hashToken("answer\n"+string(b)), time.Now().UnixMilli(), f.node.engines.bootID, refJSON(ref))
	for _, age := range []int{95, 106} {
		exec("UPDATE engine_ops SET claimed_at=?", time.Now().Add(-time.Duration(age)*time.Second).UnixMilli())
		call("answer", answer, 503)
		call("send", send, 503)
		var n int
		if err := db.QueryRow("SELECT count(*) FROM engine_ops WHERE status=0 AND result_state='unknown'").Scan(&n); err != nil || age == 95 && n != 0 || age == 106 && n != 2 {
			t.Fatal(age, n, err)
		}
	}
	call("send", SendSpec{SessionRef: ref, Text: "changed"}, 409)
	// Even when the old handle still exists, a different native ID or boot invalidates it.
	exec("UPDATE engine_ops SET session_ref=json_set(session_ref,'$.threadId','other') WHERE op_id='open'")
	call("open", spec, 410)
	exec("UPDATE engine_ops SET session_ref=? WHERE op_id='open'", refJSON(ref))
	f.node.closeEngines()
	f.node.engines, _ = NewEngineManager(1, 16, func() EngineDriver { t.Fatal("re-executed"); return nil })
	call("open", spec, 410)
}
