package collie

import "testing"

func TestCommittedProjectSearch(t *testing.T) {
	sp := testProjectMemory(t)
	commit := func(e ProjectMemoryEdit) string {
		return ledgerOK[string](t)(sp.CommitProjectMemory(testReviewer, e, ProjectMemoryReview{}))
	}
	e := memoryEdit("current", "prelude\r\n \r\n中文发布门控 Alpha")
	proposal := ledgerOK[string](t)(sp.SubmitProposal(testWorker, e, []string{"audit/42"}))
	rev := ledgerOK[string](t)(sp.ApproveProposal(testReviewer, proposal, ProjectMemoryReview{}))
	e.Content = "secret unpublished"
	ledgerOK[string](t)(sp.SubmitProposal(testWorker, e, nil))
	e.ProjectID = "other"
	e.Content = "foreign Alpha"
	commit(e)
	e.ProjectID = "project"
	e.Layer = "archive"
	e.Content = "archived Alpha"
	commit(e)
	search := func(q string, limit int, archive bool) []ProjectMemoryHit {
		return ledgerOK[[]ProjectMemoryHit](t)(sp.SearchProjectMemory("project", q, limit, archive))
	}
	hits := search("发布门控 ALPHA", 5, false)
	if len(hits) != 1 {
		t.Fatal(hits)
	}
	h := hits[0]
	if h.ProjectID != "project" || h.Layer != "current" || h.Slug != "status" || h.Rev != 1 || h.RevisionID != rev || h.Paragraph != 2 || h.Score != 1 || h.Snippet != "中文发布门控 Alpha" || len(h.Evidence) != 1 || h.Evidence[0] != "audit/42" {
		t.Fatal(h)
	}
	for _, q := range []string{"alpha missing noise", "foreign", "archived", "unpublished", "alphabet"} {
		if hits := search(q, 5, false); hits == nil || len(hits) != 0 {
			t.Fatal(q, hits)
		}
	}
	if h := search("alpha missing", 5, false); len(h) != 1 || h[0].Score != 0.5 {
		t.Fatal(h)
	}
	if h := search("alpha", 5, true); len(h) != 2 || h[0].Layer != "archive" || h[1].Layer != "current" {
		t.Fatal(h)
	}
	if h := search("alpha", 1, true); len(h) != 1 {
		t.Fatal(h)
	}
	for _, q := range []string{"", "!"} {
		if _, err := sp.SearchProjectMemory("project", q, 10, false); err == nil {
			t.Fatal(q)
		}
	}
}
