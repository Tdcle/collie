package collie

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

const dreamArchiveDiceThreshold = 0.6

// ErrDreamArchiveContentLoss is returned when an automated Dream archive plan
// would silently drop non-stale content (character bigram Dice < 0.6).
var ErrDreamArchiveContentLoss = errors.New("dream archive rejected: non-stale content lost")

type dreamArchivePlan struct {
	ProjectMemoryEdit
	revisionID, archive string
}
type dreamCursor struct{ Revision, Event int64 }

// Inspect changed heads and task documents whose acceptance changed since the
// previous pass. Cursor and heads come from a single SQLite snapshot.
func (sp *Super) dreamArchivePlans() ([]dreamArchivePlan, dreamCursor, error) {
	var before, end dreamCursor
	tx, err := sp.db.Begin()
	if err != nil {
		return nil, end, err
	}
	defer tx.Rollback()
	var raw string
	err = tx.QueryRow("SELECT v FROM kv WHERE k='dream_project_cursor'").Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &before)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, end, err
	}
	if err = tx.QueryRow(`SELECT (SELECT coalesce(max(rowid),0) FROM project_memory_revisions),
 (SELECT coalesce(max(rowid),0) FROM task_events)`).Scan(&end.Revision, &end.Event); err != nil {
		return nil, end, err
	}
	rows, err := tx.Query(`WITH accepted AS (
 SELECT DISTINCT t.project_id,t.task_id FROM task_events e JOIN tasks t USING(task_id)
 WHERE e.rowid>?2 AND e.kind='reviewed' AND NOT e.audit_only AND e.payload_json->>'decision'='accepted'
 ), changed AS (
 SELECT project_id,layer,slug FROM project_memory_revisions WHERE rowid>?1 AND layer IN ('current','tasks')
 UNION SELECT a.project_id,'tasks',a.task_id FROM accepted a
 UNION SELECT r.project_id,r.layer,r.slug FROM accepted a JOIN project_memory_revisions r
 ON r.project_id=a.project_id AND r.source_task_id=a.task_id WHERE r.layer='tasks'
 )
 SELECT d.project_id,d.layer,d.slug,d.rev,d.content,r.rev_id,r.source_task_id,r.source_attempt_id,
 coalesce(t.review_state='accepted',0)
 FROM changed c JOIN project_memory_docs d USING(project_id,layer,slug)
 JOIN project_memory_revisions r ON (r.project_id,r.layer,r.slug,r.new_rev)=(d.project_id,d.layer,d.slug,d.rev)
 LEFT JOIN tasks t ON d.layer='tasks' AND t.project_id=d.project_id AND t.task_id=coalesce(nullif(r.source_task_id,''),d.slug)
 WHERE d.content!='' AND NOT EXISTS(SELECT 1 FROM dream_trace z WHERE z.source_edit=r.reverts_rev_id) AND EXISTS (SELECT 1 FROM kv,json_each(v) p WHERE k='projects' AND p.value->>'id'=d.project_id)
 ORDER BY d.project_id,d.layer,d.slug`, before.Revision, before.Event)
	if err != nil {
		return nil, end, err
	}
	defer rows.Close()
	var plans []dreamArchivePlan
	for rows.Next() {
		var p dreamArchivePlan
		var accepted bool
		if err = rows.Scan(&p.ProjectID, &p.Layer, &p.Slug, &p.BaseRev, &p.Content, &p.revisionID, &p.SourceTaskID, &p.SourceAttemptID, &accepted); err != nil {
			return nil, end, err
		}
		switch p.Layer {
		case "current":
			p.Content, p.archive = splitStaleCurrent(p.Content)
		case "tasks":
			if accepted {
				p.archive, p.Content = p.Content, ""
			}
		}
		if p.archive != "" {
			plans = append(plans, p)
		}
	}
	return plans, end, rows.Err()
}

// Archive explicitly marked paragraphs. Preserve the remaining Markdown bytes,
// including whitespace, and ignore markers inside fenced code examples.
func splitStaleCurrent(content string) (string, string) {
	var keep, archive strings.Builder
	start := 0
	fence := ""
	for _, span := range append(paragraphBreak.FindAllStringIndex(content, -1), []int{len(content), len(content)}) {
		part := content[start:span[0]]
		marker := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(part, "- "), "* "))
		stale := fence == "" && (strings.HasPrefix(marker, "[stale] ") || strings.HasPrefix(marker, "[过时] ") || strings.HasPrefix(marker, "过时：") || strings.HasPrefix(marker, "stale: "))
		for i, line := range strings.Split(part, "\n") {
			line = strings.TrimSpace(line)
			if i > 0 && (strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || strings.HasPrefix(line, "#")) {
				stale = false
			}
			if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
				stale = false
				run := line[:len(line)-len(strings.TrimLeft(line, line[:1]))]
				if fence == "" {
					fence = run
				} else if strings.HasPrefix(run, fence) && run == line {
					fence = ""
				}
			}
		}
		if stale {
			archive.WriteString(content[start:span[1]])
		} else {
			keep.WriteString(content[start:span[1]])
		}
		start = span[1]
	}
	return keep.String(), archive.String()
}

// normalizeForDice collapses whitespace runs to single spaces and trims ends.
func normalizeForDice(s string) []rune {
	var out []rune
	inSpace := true
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !inSpace {
				out = append(out, ' ')
				inSpace = true
			}
			continue
		}
		out = append(out, r)
		inSpace = false
	}
	if len(out) > 0 && out[len(out)-1] == ' ' {
		out = out[:len(out)-1]
	}
	return out
}

// charBigramDice computes the Sørensen-Dice similarity over character bigrams.
func charBigramDice(a, b string) float64 {
	ra := normalizeForDice(a)
	rb := normalizeForDice(b)
	if len(ra) == 0 && len(rb) == 0 {
		return 1.0
	}
	if len(ra) == 0 || len(rb) == 0 {
		return 0.0
	}
	if len(ra) == 1 && len(rb) == 1 {
		if ra[0] == rb[0] {
			return 1.0
		}
		return 0.0
	}
	if len(ra) < 2 || len(rb) < 2 {
		return 0.0
	}
	counts := make(map[[2]rune]int, len(ra)-1)
	for i := 0; i < len(ra)-1; i++ {
		counts[[2]rune{ra[i], ra[i+1]}]++
	}
	inter := 0
	for i := 0; i < len(rb)-1; i++ {
		bg := [2]rune{rb[i], rb[i+1]}
		if counts[bg] > 0 {
			counts[bg]--
			inter++
		}
	}
	return float64(2*inter) / float64((len(ra)-1)+(len(rb)-1))
}

// verifyDreamArchiveRetention rejects automated archive plans that would
// silently drop non-[stale]/[过时] content below the Dice similarity threshold.
func verifyDreamArchiveRetention(before, layer, nextContent, archiveContent string) error {
	switch layer {
	case "current":
		expectedKeep, expectedArchive := splitStaleCurrent(before)
		if strings.TrimSpace(expectedKeep) != "" {
			if score := charBigramDice(expectedKeep, nextContent); score < dreamArchiveDiceThreshold {
				return fmt.Errorf("%w (keep dice=%.3f < %.1f)", ErrDreamArchiveContentLoss, score, dreamArchiveDiceThreshold)
			}
		}
		if strings.TrimSpace(expectedArchive) != "" {
			if score := charBigramDice(expectedArchive, archiveContent); score < dreamArchiveDiceThreshold {
				return fmt.Errorf("%w (archive dice=%.3f < %.1f)", ErrDreamArchiveContentLoss, score, dreamArchiveDiceThreshold)
			}
		}
	case "tasks":
		if strings.TrimSpace(before) != "" {
			if score := charBigramDice(before, archiveContent); score < dreamArchiveDiceThreshold {
				return fmt.Errorf("%w (task archive dice=%.3f < %.1f)", ErrDreamArchiveContentLoss, score, dreamArchiveDiceThreshold)
			}
		}
	}
	return nil
}

func (sp *Super) applyDreamArchive(p dreamArchivePlan) (err error) {
	if p.Layer != "current" && p.Layer != "tasks" {
		return errors.New("invalid Dream archive source")
	}
	sp.memoryMu.Lock()
	defer sp.memoryMu.Unlock()
	tx, err := sp.beginProjectMemory()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if p.Layer == "tasks" {
		var accepted bool
		err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM tasks WHERE project_id=? AND task_id=? AND review_state='accepted')`, p.ProjectID, firstNonEmpty(p.SourceTaskID, p.Slug)).Scan(&accepted)
		if err != nil || !accepted {
			return err
		}
	}
	var currentRev int64
	var currentContent string
	err = tx.QueryRow("SELECT rev,content FROM project_memory_docs WHERE project_id=? AND layer=? AND slug=?", p.ProjectID, p.Layer, p.Slug).Scan(&currentRev, &currentContent)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if errors.Is(err, sql.ErrNoRows) || currentRev != p.BaseRev {
		return ErrProjectMemoryConflict
	}
	if err := verifyDreamArchiveRetention(currentContent, p.Layer, p.Content, p.archive); err != nil {
		return err
	}
	archive := p.ProjectMemoryEdit
	archive.Layer, archive.Slug, archive.BaseRev, archive.Content = "archive", "dream-"+p.revisionID, 0, p.archive
	reviewer := ProjectMemoryActor{"router", dreamName}
	worker := ProjectMemoryActor{"worker", dreamName}
	evidence := []string{fmt.Sprintf("memory/projects/%s/%s/%s.md@%d", p.ProjectID, p.Layer, p.Slug, p.BaseRev), p.revisionID}
	// The source edit, archive proposal, and metric share the same commit point.
	type projection struct{ dst, tmp string }
	var staged []projection
	for _, edit := range []ProjectMemoryEdit{p.ProjectMemoryEdit, archive} {
		if err := edit.validate(); err != nil {
			return err
		}
		// Provenance for the original worker attempt is in the revision evidence.
		edit.SourceAttemptID = ""
		id, err := insertMemoryProposal(tx, worker, edit, evidence)
		if err != nil {
			return err
		}
		if _, err = applyMemoryChange(tx, reviewer, ProjectMemoryReview{Reason: "Dream incremental archive"}, &memoryChange{proposalID: id}); err != nil {
			return err
		}
		dst, tmp, err := sp.stageProjectMemory(edit.ProjectMemoryKey, edit.Content)
		if err != nil {
			return err
		}
		defer discardMemoryTemp(tmp)
		staged = append(staged, projection{dst, tmp})
	}
	if _, err = tx.Exec("INSERT INTO memory_review_events VALUES('dream_archive',?)", time.Now().UnixMilli()); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	for _, s := range staged {
		err = errors.Join(err, publishMemoryTemp(s.tmp, s.dst))
	}
	return err
}

func (sp *Super) archiveDreamChanges() error {
	plans, end, err := sp.dreamArchivePlans()
	if err != nil {
		return err
	}
	for _, p := range plans {
		if err := sp.applyDreamArchive(p); err != nil && !errors.Is(err, ErrProjectMemoryConflict) {
			return err
		}
	}
	raw, err := json.Marshal(end)
	if err != nil {
		return err
	}
	_, err = sp.db.Exec(`INSERT INTO kv(k,v) VALUES('dream_project_cursor',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v
 WHERE json_extract(excluded.v,'$.Revision')>=json_extract(kv.v,'$.Revision') AND json_extract(excluded.v,'$.Event')>=json_extract(kv.v,'$.Event')`, string(raw))
	return err
}

// Reverse the source edit, not the archive document. Revert checks both
// version and hash under the writer lock and preserves the archive's history.
func (sp *Super) restoreDream(actor ProjectMemoryActor, project, archive, reason string) (string, error) {
	if !actor.canReview() {
		return "", errMemoryReview
	}
	if project == "" || archive == "" || strings.TrimSpace(reason) == "" {
		return "", errors.New("project, archive revision and reason required")
	}
	var source string
	if err := sp.db.QueryRow("SELECT source_edit FROM dream_trace WHERE project_id=? AND archive=?", project, archive).Scan(&source); err != nil {
		return "", err
	}
	return sp.RevertProjectMemory(actor, source, ProjectMemoryReview{Project: project, Reason: reason})
}
