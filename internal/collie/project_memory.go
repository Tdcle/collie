package collie

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrProjectMemoryConflict       = errors.New("project memory base revision conflict")
	ErrProjectMemoryRevertConflict = errors.New("project memory has changed since the target revision")
	ErrProjectMemoryReadOnly       = errors.New("project memory projection is read-only; submit a proposal for review")
	errMemoryReview                = errors.New("project memory review requires a router or human identity")
	memoryComponent                = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,127}$")
)

// ProjectMemoryActor is supplied by a trusted caller, separately from the
// proposed edit. In particular, proposal data never supplies a review role.
type ProjectMemoryActor struct{ Role, Name string }

func (a ProjectMemoryActor) canReview() bool {
	return strings.TrimSpace(a.Name) != "" && (a.Role == "router" || a.Role == "human")
}

type ProjectMemoryKey struct {
	ProjectID string `json:"project_id"`
	Layer     string `json:"layer"`
	Slug      string `json:"slug"`
}

func (k ProjectMemoryKey) validate() error {
	switch k.Layer {
	case "current", "decisions", "conventions", "tasks", "archive":
	default:
		return fmt.Errorf("unknown project memory layer %q", k.Layer)
	}
	for _, component := range []string{k.ProjectID, k.Slug} {
		if !memoryComponent.MatchString(component) || reservedMemoryName(component) {
			return fmt.Errorf("invalid project memory path component %q", component)
		}
	}
	return nil
}

func reservedMemoryName(s string) bool {
	switch s {
	case "aux", "con", "nul", "prn":
		return true
	}
	return len(s) == 4 && (s[:3] == "com" || s[:3] == "lpt") && s[3] >= '0' && s[3] <= '9'
}

type ProjectMemoryEdit struct {
	ProjectMemoryKey
	BaseRev                                int64
	Content, SourceTaskID, SourceAttemptID string
	Section, Append, Remove                string
}

func (e ProjectMemoryEdit) isSectionEdit() bool {
	return e.Section != "" || e.Append != "" || e.Remove != ""
}

func (e ProjectMemoryEdit) validate() error {
	if e.isSectionEdit() {
		if e.Content != "" {
			return errors.New("cannot combine --section with full content")
		}
		sec := normalizeSectionTitle(e.Section)
		if sec == "" || strings.ContainsAny(sec, "\r\n") || !utf8.ValidString(sec) {
			return errors.New("invalid --section title")
		}
		if strings.TrimSpace(e.Append) == "" && strings.TrimSpace(e.Remove) == "" {
			return errors.New("--section requires --append or --remove")
		}
		if len(e.Append) > 64<<10 || !utf8.ValidString(e.Append) || len(e.Remove) > 64<<10 || !utf8.ValidString(e.Remove) {
			return errors.New("project memory section edit must be UTF-8 and at most 64 KiB")
		}
	} else {
		if len(e.Content) > 64<<10 || !utf8.ValidString(e.Content) {
			return errors.New("project memory must be UTF-8 and at most 64 KiB")
		}
	}
	if e.BaseRev < 0 {
		return errors.New("negative project memory base revision")
	}
	return e.ProjectMemoryKey.validate()
}

func normalizeSectionTitle(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "## ") {
		s = strings.TrimSpace(s[3:])
	}
	return s
}

func normalizeSectionLine(line string) string {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) == 0 {
		return ""
	}
	return strings.Join(fields, " ")
}

// parseMarkdownFence detects CommonMark fenced code block delimiters (``` or ~~~)
// with up to 3 leading spaces.
func parseMarkdownFence(line string) (byte, int, string, bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) {
		return 0, 0, "", false
	}
	ch := line[i]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	j := i
	for j < len(line) && line[j] == ch {
		j++
	}
	n := j - i
	if n < 3 {
		return 0, 0, "", false
	}
	return ch, n, line[j:], true
}

type mdSection struct {
	heading string
	title   string
	lines   []string
}

// applyMarkdownSectionEdit performs a fenced-code-block-aware H2 (`## `) section
// merge: optional line removal in the target section followed by optional
// line-level normalized deduplicated append (creating `## <section>` at EOF if
// absent).
func applyMarkdownSectionEdit(doc, section, appendText, removeText string) (string, error) {
	target := normalizeSectionTitle(section)
	if target == "" || strings.ContainsAny(target, "\r\n") {
		return "", errors.New("invalid --section title")
	}
	doc = strings.ReplaceAll(doc, "\r\n", "\n")

	var preamble []string
	var sections []mdSection
	if doc != "" {
		rawLines := strings.Split(strings.TrimRight(doc, "\n"), "\n")
		var fenceChar byte
		var fenceLen int
		for _, line := range rawLines {
			if fenceChar != 0 {
				if ch, n, rest, ok := parseMarkdownFence(line); ok && ch == fenceChar && n >= fenceLen && strings.TrimSpace(rest) == "" {
					fenceChar, fenceLen = 0, 0
				}
				if len(sections) == 0 {
					preamble = append(preamble, line)
				} else {
					sections[len(sections)-1].lines = append(sections[len(sections)-1].lines, line)
				}
				continue
			}
			if ch, n, rest, ok := parseMarkdownFence(line); ok {
				if ch != '`' || !strings.ContainsRune(rest, '`') {
					fenceChar, fenceLen = ch, n
				}
			} else if strings.HasPrefix(line, "## ") {
				sections = append(sections, mdSection{
					heading: line,
					title:   strings.TrimSpace(line[3:]),
				})
				continue
			}
			if len(sections) == 0 {
				preamble = append(preamble, line)
			} else {
				sections[len(sections)-1].lines = append(sections[len(sections)-1].lines, line)
			}
		}
	}

	idx := -1
	for i := range sections {
		if sections[i].title == target {
			idx = i
			break
		}
	}

	if strings.TrimSpace(removeText) != "" {
		if idx < 0 {
			if strings.TrimSpace(appendText) == "" {
				return "", fmt.Errorf("section %q not found", target)
			}
		} else {
			rmSet := map[string]bool{}
			for _, rl := range strings.Split(strings.ReplaceAll(removeText, "\r\n", "\n"), "\n") {
				if norm := normalizeSectionLine(rl); norm != "" {
					rmSet[norm] = true
				}
			}
			filtered := make([]string, 0, len(sections[idx].lines))
			for _, l := range sections[idx].lines {
				if norm := normalizeSectionLine(l); norm != "" && rmSet[norm] {
					continue
				}
				filtered = append(filtered, l)
			}
			sections[idx].lines = filtered
		}
	}

	if strings.TrimSpace(appendText) != "" {
		if idx < 0 {
			sections = append(sections, mdSection{
				heading: "## " + target,
				title:   target,
			})
			idx = len(sections) - 1
		}
		seen := map[string]bool{}
		for _, l := range sections[idx].lines {
			if norm := normalizeSectionLine(l); norm != "" {
				seen[norm] = true
			}
		}
		appLines := strings.Split(strings.ReplaceAll(appendText, "\r\n", "\n"), "\n")
		for len(appLines) > 0 && strings.TrimSpace(appLines[0]) == "" {
			appLines = appLines[1:]
		}
		for len(appLines) > 0 && strings.TrimSpace(appLines[len(appLines)-1]) == "" {
			appLines = appLines[:len(appLines)-1]
		}
		var toAdd []string
		for _, al := range appLines {
			norm := normalizeSectionLine(al)
			if norm == "" {
				if len(toAdd) > 0 && strings.TrimSpace(toAdd[len(toAdd)-1]) != "" {
					toAdd = append(toAdd, "")
				}
				continue
			}
			if !seen[norm] {
				seen[norm] = true
				toAdd = append(toAdd, al)
			}
		}
		for len(toAdd) > 0 && strings.TrimSpace(toAdd[len(toAdd)-1]) == "" {
			toAdd = toAdd[:len(toAdd)-1]
		}
		if len(toAdd) > 0 {
			sections[idx].lines = trimTrailingBlankLines(sections[idx].lines)
			sections[idx].lines = append(sections[idx].lines, toAdd...)
		}
	}

	var blocks []string
	preamble = trimTrailingBlankLines(preamble)
	if len(preamble) > 0 {
		blocks = append(blocks, strings.Join(preamble, "\n"))
	}
	for _, sec := range sections {
		lines := trimTrailingBlankLines(sec.lines)
		if len(lines) == 0 {
			blocks = append(blocks, sec.heading)
		} else {
			blocks = append(blocks, sec.heading+"\n"+strings.Join(lines, "\n"))
		}
	}
	if len(blocks) == 0 {
		return "", nil
	}
	return strings.Join(blocks, "\n\n") + "\n", nil
}

func trimTrailingBlankLines(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

type ProjectMemoryReview struct {
	Project string
	Reason  string
	Force   bool
}

type ProjectMemoryDoc struct {
	SourceRevision  string `json:"source_rev_id,omitempty"`
	RestoreRevision string `json:"restore_rev_id,omitempty"`
	ProjectMemoryKey
	SourceTaskID    string   `json:"source_task_id,omitempty"`
	SourceAttemptID string   `json:"source_attempt_id,omitempty"`
	RevisionID      string   `json:"rev_id"`
	Evidence        []string `json:"evidence_refs,omitempty"`
	Content         string   `json:"content"`
	ContentHash     string   `json:"content_hash"`
	Rev             int64    `json:"rev"`
}

// ProjectMemoryDocs reads authoritative Markdown. Archive is opt-in.
func (sp *Super) ProjectMemoryDocs(projectID string, includeArchive bool) ([]ProjectMemoryDoc, error) {
	rows, err := sp.db.Query(`SELECT d.project_id,d.layer,d.slug,d.content,d.content_hash,d.rev,r.rev_id,r.source_task_id,r.source_attempt_id,coalesce(p.evidence_refs,'[]'),coalesce(a.original,''),coalesce(a.source_edit,'')
 FROM project_memory_docs d JOIN project_memory_revisions r ON (r.project_id,r.layer,r.slug,r.new_rev)=(d.project_id,d.layer,d.slug,d.rev)
 LEFT JOIN project_memory_proposals p ON p.proposal_id=r.proposal_id
 LEFT JOIN dream_trace a ON a.archive=r.rev_id
 WHERE d.project_id=? AND (? OR d.layer!='archive') ORDER BY d.layer,d.slug`, projectID, includeArchive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var docs []ProjectMemoryDoc
	for rows.Next() {
		var d ProjectMemoryDoc
		var refs string
		if err := rows.Scan(&d.ProjectID, &d.Layer, &d.Slug, &d.Content, &d.ContentHash, &d.Rev, &d.RevisionID, &d.SourceTaskID, &d.SourceAttemptID, &refs, &d.SourceRevision, &d.RestoreRevision); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(refs), &d.Evidence); err != nil {
			return nil, err
		}
		docs = append(docs, d)
	}
	return docs, rows.Err()
}

// Acquire the SQLite writer before reading a base revision (also works for
// separate connections to the WAL, without a deferred read-to-write upgrade).
func (sp *Super) beginProjectMemory() (*sql.Tx, error) {
	tx, err := sp.db.Begin()
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec("UPDATE project_memory_docs SET rev=rev WHERE 0"); err != nil {
		tx.Rollback()
		return nil, err
	}
	return tx, nil
}

func validateMemorySource(tx *sql.Tx, e ProjectMemoryEdit, worker string) error {
	var exists bool
	err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM kv,json_each(kv.v) p WHERE kv.k='projects' AND json_extract(p.value,'$.id')=?)", e.ProjectID).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("unknown project ID %q", e.ProjectID)
	}
	if e.SourceTaskID != "" || e.SourceAttemptID != "" {
		err = tx.QueryRow(`SELECT EXISTS(
			SELECT 1 FROM tasks t WHERE task_id=? AND project_id IN ('',?)
			AND (?='' OR EXISTS (
				SELECT 1 FROM task_attempts a WHERE a.task_id=t.task_id AND a.attempt_id=?
				AND (?='' OR a.worker_name=?))))`,
			e.SourceTaskID, e.ProjectID, e.SourceAttemptID, e.SourceAttemptID, worker, worker).Scan(&exists)
		if err != nil {
			return err
		}
		if !exists {
			return errors.New("invalid project memory source task or attempt")
		}
	}
	return nil
}

func (sp *Super) SubmitProposal(worker ProjectMemoryActor, edit ProjectMemoryEdit, evidence []string) (string, error) {
	if worker.Role != "worker" || strings.TrimSpace(worker.Name) == "" {
		return "", errors.New("proposal requires a worker identity")
	}
	if err := edit.validate(); err != nil {
		return "", err
	}
	tx, err := sp.beginProjectMemory()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	id, err := insertMemoryProposal(tx, worker, edit, evidence)
	if err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return id, nil
}

func insertMemoryProposal(tx *sql.Tx, worker ProjectMemoryActor, edit ProjectMemoryEdit, evidence []string) (string, error) {
	if err := validateMemorySource(tx, edit, worker.Name); err != nil {
		return "", err
	}
	if edit.isSectionEdit() {
		var rev int64
		var before string
		err := tx.QueryRow("SELECT rev,content FROM project_memory_docs WHERE project_id=? AND layer=? AND slug=?", edit.ProjectID, edit.Layer, edit.Slug).Scan(&rev, &before)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if rev != edit.BaseRev {
			return "", ErrProjectMemoryConflict
		}
		merged, err := applyMarkdownSectionEdit(before, edit.Section, edit.Append, edit.Remove)
		if err != nil {
			return "", err
		}
		if len(merged) > 64<<10 || !utf8.ValidString(merged) {
			return "", errors.New("project memory must be UTF-8 and at most 64 KiB")
		}
		edit.Content = merged
	}
	refs, err := json.Marshal(evidence)
	if err != nil {
		return "", err
	}
	id := newUUIDv4()
	_, err = tx.Exec(`INSERT INTO project_memory_proposals
	(proposal_id,project_id,layer,slug,base_rev,proposed_content,evidence_refs,status,author,source_task_id,source_attempt_id)
	VALUES(?,?,?,?,?,?,?,'pending',?,?,?)`, id, edit.ProjectID, edit.Layer, edit.Slug, edit.BaseRev, edit.Content, string(refs), worker.Name, edit.SourceTaskID, edit.SourceAttemptID)
	if err != nil {
		return "", err
	}
	return id, nil
}

func (sp *Super) RejectProposal(actor ProjectMemoryActor, id, reason string) error {
	return sp.rejectProjectProposal(actor, "", id, reason)
}
func (sp *Super) rejectProjectProposal(actor ProjectMemoryActor, project, id, reason string) (err error) {
	if strings.TrimSpace(reason) == "" {
		return errors.New("review reason required")
	}
	defer func() { err = sp.recordMemoryConflict(err) }()
	if !actor.canReview() {
		return errMemoryReview
	}
	result, err := sp.db.Exec("UPDATE project_memory_proposals SET status='rejected',reviewer=?,reason=? WHERE proposal_id=? AND status='pending' AND (?='' OR project_id=?)", actor.Name, reason, id, project, project)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return ErrProjectMemoryConflict
	}
	return err
}

type memoryChange struct {
	ProjectMemoryEdit
	author, proposalID, revertsID string
	targetHash                    string
	autoBase                      bool
}

func (sp *Super) CommitProjectMemory(actor ProjectMemoryActor, edit ProjectMemoryEdit, review ProjectMemoryReview) (string, error) {
	return sp.reviewProjectMemory(actor, review, memoryChange{ProjectMemoryEdit: edit, author: actor.Name})
}

// WriteProjectMemory directly commits an edit (auto-resolving base_rev when
// autoBase is true) while still recording a full revision entry for revert/restore.
func (sp *Super) WriteProjectMemory(actor ProjectMemoryActor, edit ProjectMemoryEdit, review ProjectMemoryReview, autoBase bool) (string, error) {
	author := actor.Name
	reviewer := actor
	if actor.Role == "worker" {
		if strings.TrimSpace(actor.Name) == "" {
			return "", errors.New("project memory write requires a non-empty worker identity")
		}
		reviewer = ProjectMemoryActor{Role: "router", Name: "auto"}
	}
	if strings.TrimSpace(review.Reason) == "" {
		review.Reason = "direct write"
	}
	return sp.reviewProjectMemory(reviewer, review, memoryChange{
		ProjectMemoryEdit: edit,
		author:            author,
		autoBase:          autoBase,
	})
}
func (sp *Super) ApproveProposal(actor ProjectMemoryActor, id string, review ProjectMemoryReview) (string, error) {
	if id == "" {
		return "", errors.New("missing proposal ID")
	}
	return sp.reviewProjectMemory(actor, review, memoryChange{proposalID: id})
}
func (sp *Super) RevertProjectMemory(actor ProjectMemoryActor, revID string, review ProjectMemoryReview) (string, error) {
	if revID == "" {
		return "", errors.New("missing revision ID")
	}
	return sp.reviewProjectMemory(actor, review, memoryChange{author: actor.Name, revertsID: revID})
}

func (c *memoryChange) load(tx *sql.Tx) error {
	if c.proposalID != "" {
		var status string
		err := tx.QueryRow(`SELECT project_id,layer,slug,base_rev,proposed_content,author,source_task_id,source_attempt_id,status
		FROM project_memory_proposals WHERE proposal_id=?`, c.proposalID).Scan(&c.ProjectID, &c.Layer, &c.Slug, &c.BaseRev, &c.Content, &c.author, &c.SourceTaskID, &c.SourceAttemptID, &status)
		if err != nil {
			return err
		}
		if status != "pending" {
			return ErrProjectMemoryConflict
		}
	}
	if c.revertsID != "" {
		return tx.QueryRow(`SELECT project_id,layer,slug,new_rev,after_hash,before_content,source_task_id,source_attempt_id FROM project_memory_revisions WHERE rev_id=?`, c.revertsID).Scan(&c.ProjectID, &c.Layer, &c.Slug, &c.BaseRev, &c.targetHash, &c.Content, &c.SourceTaskID, &c.SourceAttemptID)
	}
	return nil
}

func memoryHash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func (sp *Super) recordMemoryConflict(err error) error {
	if errors.Is(err, ErrProjectMemoryConflict) || errors.Is(err, ErrProjectMemoryRevertConflict) {
		_, e := sp.db.Exec("INSERT INTO memory_review_events VALUES('conflict',?)", time.Now().UnixMilli())
		return errors.Join(err, e)
	}
	return err
}

func (sp *Super) reviewProjectMemory(actor ProjectMemoryActor, review ProjectMemoryReview, c memoryChange) (_ string, err error) {
	defer func() { err = sp.recordMemoryConflict(err) }()
	if !actor.canReview() {
		return "", errMemoryReview
	}
	sp.memoryMu.Lock()
	defer sp.memoryMu.Unlock()
	tx, err := sp.beginProjectMemory()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	id, err := applyMemoryChange(tx, actor, review, &c)
	if err != nil {
		return "", err
	}
	// Prepare the complete read-only file before committing. SQLite is the
	// durable commit point. A crash before rename is healed from docs on open.
	dst, tmp, err := sp.stageProjectMemory(c.ProjectMemoryKey, c.Content)
	if err != nil {
		return "", err
	}
	defer discardMemoryTemp(tmp)
	if err = tx.Commit(); err != nil {
		return "", err
	}
	if c.revertsID == "" && c.ProjectID != "" {
		sp.resetQuietProjectTurns(c.ProjectID)
	}
	if err = publishMemoryTemp(tmp, dst); err != nil {
		return id, fmt.Errorf("project memory revision %s committed; projection pending: %w", id, err)
	}
	return id, nil
}

func applyMemoryChange(tx *sql.Tx, actor ProjectMemoryActor, review ProjectMemoryReview, c *memoryChange) (string, error) {
	if err := c.load(tx); err != nil {
		return "", err
	}
	if review.Project != "" && c.ProjectID != review.Project {
		return "", ErrProjectMemoryConflict
	}
	if err := c.validate(); err != nil {
		return "", err
	}
	if err := validateMemorySource(tx, c.ProjectMemoryEdit, ""); err != nil {
		return "", err
	}

	var rev int64
	var before string
	beforeHash := memoryHash("")
	err := tx.QueryRow("SELECT rev,content,content_hash FROM project_memory_docs WHERE project_id=? AND layer=? AND slug=?", c.ProjectID, c.Layer, c.Slug).Scan(&rev, &before, &beforeHash)
	if err != nil && err != sql.ErrNoRows {
		return "", err
	}
	if c.autoBase {
		c.BaseRev = rev
	}
	if c.revertsID != "" && (rev != c.BaseRev || beforeHash != c.targetHash) {
		return "", ErrProjectMemoryRevertConflict
	}
	if rev != c.BaseRev {
		return "", ErrProjectMemoryConflict
	}
	if c.isSectionEdit() {
		merged, err := applyMarkdownSectionEdit(before, c.Section, c.Append, c.Remove)
		if err != nil {
			return "", err
		}
		if len(merged) > 64<<10 || !utf8.ValidString(merged) {
			return "", errors.New("project memory must be UTF-8 and at most 64 KiB")
		}
		c.Content = merged
	}
	if c.Layer == "decisions" && !review.Force && !strings.HasPrefix(c.Content, before) {
		return "", errors.New("decisions are append-only unless the reviewer explicitly forces replacement")
	}

	id, afterHash := newUUIDv4(), memoryHash(c.Content)
	_, err = tx.Exec(`INSERT INTO project_memory_docs(project_id,layer,slug,content,rev,content_hash) VALUES(?,?,?,?,?,?)
	ON CONFLICT(project_id,layer,slug) DO UPDATE SET content=excluded.content,rev=excluded.rev,content_hash=excluded.content_hash`, c.ProjectID, c.Layer, c.Slug, c.Content, rev+1, afterHash)
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(`INSERT INTO project_memory_revisions(rev_id,project_id,layer,slug,base_rev,new_rev,before_hash,after_hash,before_content,after_content,author,reviewer,source_task_id,source_attempt_id,reason,created_at,proposal_id,reverts_rev_id)
	VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,NULLIF(?,''),NULLIF(?,''))`, id, c.ProjectID, c.Layer, c.Slug, rev, rev+1, beforeHash, afterHash, before, c.Content, c.author, actor.Name, c.SourceTaskID, c.SourceAttemptID, review.Reason, time.Now().UnixMilli(), c.proposalID, c.revertsID)
	if err != nil {
		return "", err
	}
	if c.proposalID != "" {
		_, err = tx.Exec("UPDATE project_memory_proposals SET status='approved',reviewer=?,reason=? WHERE proposal_id=?", actor.Name, review.Reason, c.proposalID)
		if err != nil {
			return "", err
		}
	}
	return id, nil
}

func discardMemoryTemp(tmp string) {
	if runtime.GOOS == "windows" {
		_ = os.Chmod(tmp, 0600)
	}
	_ = os.Remove(tmp)
}

func publishMemoryTemp(tmp, dst string) error {
	if runtime.GOOS == "windows" {
		// MoveFileEx cannot replace a destination with FILE_ATTRIBUTE_READONLY.
		if err := os.Chmod(dst, 0600); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		if runtime.GOOS == "windows" {
			_ = os.Chmod(dst, 0400)
		}
		return err
	}
	return nil
}

func (sp *Super) stageProjectMemory(k ProjectMemoryKey, content string) (string, string, error) {
	rel := filepath.Join("projects", k.ProjectID, k.Layer, k.Slug+".md")
	dst := filepath.Join(sp.memDir(), rel)
	if err := checkMemoryPath(sp.routerDir(), filepath.Join("memory", rel)); err != nil {
		return "", "", err
	}
	if st, err := os.Stat(dst); err == nil && !st.Mode().IsRegular() {
		return "", "", fmt.Errorf("invalid project memory projection %s", dst)
	}
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", "", err
	}
	f, err := os.CreateTemp(dir, ".projection-*")
	if err != nil {
		return "", "", err
	}
	if _, err = f.WriteString(content); err == nil {
		err = f.Chmod(0400)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		discardMemoryTemp(f.Name())
		return "", "", err
	}
	return dst, f.Name(), nil
}

// Restore missing, stale or writable projections without creating revisions.
func (sp *Super) rebuildProjectMemoryProjections() error {
	sp.memoryMu.Lock()
	defer sp.memoryMu.Unlock()
	rows, err := sp.db.Query("SELECT project_id,layer,slug,content FROM project_memory_docs")
	if err != nil {
		return err
	}
	defer rows.Close()
	var failures []error
	for rows.Next() {
		var k ProjectMemoryKey
		var content string
		if err := rows.Scan(&k.ProjectID, &k.Layer, &k.Slug, &content); err != nil {
			return err
		}
		if err := k.validate(); err != nil {
			return err
		}
		rel := filepath.Join("memory", "projects", k.ProjectID, k.Layer, k.Slug+".md")
		if err := checkMemoryPath(sp.routerDir(), rel); err != nil {
			failures = append(failures, err)
			continue
		}
		dst := filepath.Join(sp.routerDir(), rel)
		if st, err := os.Stat(dst); err == nil && st.Mode().IsRegular() && st.Size() == int64(len(content)) && st.Mode().Perm()&0222 == 0 {
			if b, err := os.ReadFile(dst); err == nil && bytes.Equal(b, []byte(content)) {
				continue
			}
		}
		dst, tmp, err := sp.stageProjectMemory(k, content)
		if err == nil {
			err = publishMemoryTemp(tmp, dst)
			discardMemoryTemp(tmp)
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(append(failures, rows.Err())...)
}
