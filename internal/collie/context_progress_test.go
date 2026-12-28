package collie

import (
	"database/sql"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBuildContextSkipsEmptyRevisions(t *testing.T) {
	for _, previous := range []map[string]int64{nil, {}, {"tasks/old": 1}} {
		req := ContextRequest{Binding: ProjectBinding{ProjectID: "p"}, Previous: previous, Query: "old", Brief: "task", Contract: ledgerContract()}
		want := BuildContext(req)
		for _, layer := range []string{"current", "tasks", "conventions", "decisions"} {
			req.Documents = append(req.Documents, ProjectMemoryDoc{ProjectMemoryKey: ProjectMemoryKey{"p", layer, "old"}, Rev: 2, Content: " \r\n\t　", Evidence: []string{"ghost-ref"}})
		}
		if got := BuildContext(req); !reflect.DeepEqual(got, want) {
			t.Fatalf("empty docs changed packet: %+v", got)
		}
		req.Documents = append(req.Documents, ProjectMemoryDoc{ProjectMemoryKey: ProjectMemoryKey{"p", "tasks", "live"}, Rev: 1, Content: "real", Evidence: []string{"live-ref"}})
		got := BuildContext(req)
		if len(got.Sources) != 1 || got.Sources[0].Slug != "live" || !strings.Contains(got.Text, "live-ref") || strings.Contains(got.Text, "ghost-ref") || strings.Contains(got.Text, "(empty)") {
			t.Fatalf("empty revision or evidence leaked: %+v", got)
		}
	}
}

func seedProgressDoc(t *testing.T, sp *Super, layer, slug, body string) {
	t.Helper()
	exec := ledgerOK[sql.Result](t)
	exec(sp.db.Exec(`INSERT INTO project_memory_docs(project_id,layer,slug,content,rev,content_hash) VALUES('p',?,?,?,1,'h')`, layer, slug, body))
	exec(sp.db.Exec(`INSERT INTO project_memory_revisions(rev_id,project_id,layer,slug,base_rev,new_rev,before_hash,after_hash,before_content,after_content,author,reviewer,source_task_id,source_attempt_id,reason,created_at)
 VALUES(?,'p',?,?,0,1,'','h','',?,'test','test','t','a','seed',1)`, layer+"-"+slug, layer, slug, body))
}

func progressTurn(t *testing.T, sp *Super, key, query string, ack bool) (ContextPacket, map[string]int64) {
	t.Helper()
	d := memoryDelivery{key: key, session: "worker/test", first: key == "first", ContextRequest: ContextRequest{Binding: ProjectBinding{ProjectID: "p"}, Query: query}}
	p := ledgerOK[ContextPacket](t)(sp.prepareMemory(d))
	if p.Tokens > p.Budget || !utf8.ValidString(p.Text) {
		t.Fatal("invalid packet")
	}
	var raw string
	if err := sp.db.QueryRow("SELECT versions FROM context_packets WHERE packet_key=?", key).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var versions map[string]int64
	if err := json.Unmarshal([]byte(raw), &versions); err != nil {
		t.Fatal(err)
	}
	if ack {
		if err := sp.acknowledgeMemory(key, ""); err != nil {
			t.Fatal(err)
		}
	}
	return p, versions
}

func TestPrepareMemoryTruncatedCurrentResumesAfterAck(t *testing.T) {
	_, sp := newTestServerEnv(t)
	body := "START" + strings.Repeat("测", 1800) + "END"
	seedProgressDoc(t, sp, "current", "current", body)
	const key = "current/current"
	first, v := progressTurn(t, sp, "first", "", false)
	offset := first.Partial[key].Offset
	if v[key] != 0 || offset <= 0 || offset >= len(body) || !strings.HasSuffix(first.Text, body[:offset]+"…") || len(first.Sources) != 1 {
		t.Fatal("prefix was lost or acknowledged as complete", v, offset)
	}
	retry, _ := progressTurn(t, sp, "retry", "", false)
	if retry.Text != first.Text {
		t.Fatal("unacknowledged packet moved cursor")
	}
	pinned, _ := progressTurn(t, sp, "first", "", true)
	if !reflect.DeepEqual(first, pinned) {
		t.Fatal("pinned packet changed")
	}
	last, v := progressTurn(t, sp, "next", "", true)
	if !strings.HasSuffix(last.Text, "…"+body[offset:]) || strings.Contains(last.Text, "START") || v[key] != 1 {
		t.Fatal("missing or repeated suffix", v)
	}
	if p, _ := progressTurn(t, sp, "done", "", true); p.Text != "" || len(p.Sources) > 0 {
		t.Fatal("complete revision repeated")
	}
}

func TestPrepareMemoryPrunedSectionsAndFullDedup(t *testing.T) {
	for _, layer := range []string{"conventions", "decisions"} {
		t.Run(layer, func(t *testing.T) {
			_, sp := newTestServerEnv(t)
			seedProgressDoc(t, sp, "current", "current", "FULL")
			body := "preamble\n## Alpha\nfirst-rule\n## Beta\nsecond-rule\n## History\n" + strings.Repeat("旧", 1800)
			seedProgressDoc(t, sp, layer, "rules", body)
			key := layer + "/rules"
			first, v := progressTurn(t, sp, "first", "alpha", true)
			if v["current/current"] != 1 || v[key] != 0 || len(first.Sources) != 2 || !strings.Contains(first.Text, "first-rule") || strings.Contains(first.Text, "second-rule") {
				t.Fatal(first.Text, v)
			}
			for _, q := range []string{"unrelated", "alpha"} {
				p, v := progressTurn(t, sp, q, q, true)
				if p.Text != "" || len(p.Sources) > 0 || v[key] != 0 || v["current/current"] != 1 {
					t.Fatal("unexpected replay", p.Text, v)
				}
			}
			second, v := progressTurn(t, sp, "next", "alpha beta", true)
			if len(second.Sources) != 1 || !strings.Contains(second.Text, "second-rule") || strings.Contains(second.Text, "first-rule") || strings.Contains(second.Text, "preamble") || v[key] != 0 {
				t.Fatal(second.Text, v)
			}
			doc := ProjectMemoryDoc{ProjectMemoryKey: ProjectMemoryKey{"p", layer, "rules"}, Rev: 2, Content: body}
			p := BuildContext(ContextRequest{Binding: ProjectBinding{ProjectID: "p"}, Documents: []ProjectMemoryDoc{doc}, Query: "alpha", Previous: v, partial: second.Partial})
			if !strings.Contains(p.Text, "first-rule") {
				t.Fatal("progress leaked into a new revision")
			}
		})
	}
}
