package collie

import (
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxPitfallsCount  = 200
	maxPitfallRecalls = 3
)

type Pitfall struct {
	ID          string `json:"id"`
	ProjectID   string `json:"project_id"`
	Scene       string `json:"scene"`
	Avoid       string `json:"avoid"`
	Want        string `json:"want"`
	RecallTerms string `json:"recall_terms,omitempty"`
	Hits        int64  `json:"hits"`
	LastHitAt   string `json:"last_hit_at,omitempty"`
	Enabled     bool   `json:"enabled"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

func (sp *Super) AddPitfall(p Pitfall) (Pitfall, error) {
	if sp == nil || sp.db == nil {
		return Pitfall{}, errors.New("database unavailable")
	}
	p.ProjectID = strings.TrimSpace(p.ProjectID)
	p.Scene = strings.TrimSpace(p.Scene)
	p.Avoid = strings.TrimSpace(p.Avoid)
	p.Want = strings.TrimSpace(p.Want)
	p.RecallTerms = strings.TrimSpace(p.RecallTerms)
	if p.ProjectID != "" && (!memoryComponent.MatchString(p.ProjectID) || reservedMemoryName(p.ProjectID)) {
		return Pitfall{}, fmt.Errorf("invalid project_id %q", p.ProjectID)
	}
	if p.Scene == "" || p.Avoid == "" || p.Want == "" {
		return Pitfall{}, errors.New("--scene, --avoid, and --want are required")
	}
	for _, s := range []string{p.Scene, p.Avoid, p.Want, p.RecallTerms} {
		if !utf8.ValidString(s) || len(s) > 4096 {
			return Pitfall{}, errors.New("pitfall fields must be valid UTF-8 and at most 4096 bytes")
		}
	}
	if strings.TrimSpace(p.ID) == "" {
		p.ID = "pf-" + strings.ReplaceAll(newUUIDv4(), "-", "")[:12]
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if p.CreatedAt == "" {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	p.Enabled = true
	p.Hits = 0

	tx, err := sp.db.Begin()
	if err != nil {
		return Pitfall{}, err
	}
	defer tx.Rollback()

	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM pitfalls").Scan(&count); err != nil {
		return Pitfall{}, err
	}
	if count >= maxPitfallsCount {
		evict := count - maxPitfallsCount + 1
		if _, err := tx.Exec(`DELETE FROM pitfalls WHERE id IN (
			SELECT id FROM pitfalls
			ORDER BY enabled ASC, CASE WHEN last_hit_at <> '' THEN last_hit_at ELSE updated_at END ASC, hits ASC, id ASC
			LIMIT ?
		)`, evict); err != nil {
			return Pitfall{}, err
		}
	}
	_, err = tx.Exec(`INSERT INTO pitfalls(id,project_id,scene,avoid,want,recall_terms,hits,last_hit_at,enabled,created_at,updated_at)
		VALUES(?,?,?,?,?,?,0,'',1,?,?)`,
		p.ID, p.ProjectID, p.Scene, p.Avoid, p.Want, p.RecallTerms, p.CreatedAt, p.UpdatedAt)
	if err != nil {
		return Pitfall{}, err
	}
	if err := tx.Commit(); err != nil {
		return Pitfall{}, err
	}
	return p, nil
}

func (sp *Super) ListPitfalls(projectID string, includeAll bool) ([]Pitfall, error) {
	if sp == nil || sp.db == nil {
		return nil, errors.New("database unavailable")
	}
	projectID = strings.TrimSpace(projectID)
	var (
		rows *sql.Rows
		err  error
	)
	db := sp.readDB()
	if projectID != "" {
		if includeAll {
			rows, err = db.Query(`SELECT id,project_id,scene,avoid,want,recall_terms,hits,last_hit_at,enabled,created_at,updated_at
				FROM pitfalls WHERE project_id IN ('',?) ORDER BY CASE WHEN last_hit_at <> '' THEN last_hit_at ELSE updated_at END DESC, hits DESC, id ASC`, projectID)
		} else {
			rows, err = db.Query(`SELECT id,project_id,scene,avoid,want,recall_terms,hits,last_hit_at,enabled,created_at,updated_at
				FROM pitfalls WHERE enabled=1 AND project_id IN ('',?) ORDER BY CASE WHEN last_hit_at <> '' THEN last_hit_at ELSE updated_at END DESC, hits DESC, id ASC`, projectID)
		}
	} else {
		if includeAll {
			rows, err = db.Query(`SELECT id,project_id,scene,avoid,want,recall_terms,hits,last_hit_at,enabled,created_at,updated_at
				FROM pitfalls ORDER BY CASE WHEN last_hit_at <> '' THEN last_hit_at ELSE updated_at END DESC, hits DESC, id ASC`)
		} else {
			rows, err = db.Query(`SELECT id,project_id,scene,avoid,want,recall_terms,hits,last_hit_at,enabled,created_at,updated_at
				FROM pitfalls WHERE enabled=1 ORDER BY CASE WHEN last_hit_at <> '' THEN last_hit_at ELSE updated_at END DESC, hits DESC, id ASC`)
		}
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Pitfall{}
	for rows.Next() {
		var p Pitfall
		var enabled int
		if err := rows.Scan(&p.ID, &p.ProjectID, &p.Scene, &p.Avoid, &p.Want, &p.RecallTerms, &p.Hits, &p.LastHitAt, &enabled, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Enabled = enabled != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

func (sp *Super) ActivePitfallsForProject(projectID string) ([]Pitfall, error) {
	if sp == nil || sp.db == nil {
		return nil, nil
	}
	projectID = strings.TrimSpace(projectID)
	rows, err := sp.readDB().Query(`SELECT id,project_id,scene,avoid,want,recall_terms,hits,last_hit_at,enabled,created_at,updated_at
		FROM pitfalls WHERE enabled=1 AND (project_id='' OR project_id=?)
		ORDER BY CASE WHEN last_hit_at <> '' THEN last_hit_at ELSE updated_at END DESC, hits DESC, id ASC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Pitfall
	for rows.Next() {
		var p Pitfall
		var enabled int
		if err := rows.Scan(&p.ID, &p.ProjectID, &p.Scene, &p.Avoid, &p.Want, &p.RecallTerms, &p.Hits, &p.LastHitAt, &enabled, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Enabled = enabled != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

func (sp *Super) DeletePitfall(id string) error {
	if sp == nil || sp.db == nil {
		return errors.New("database unavailable")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("pitfall id is required")
	}
	res, err := sp.db.Exec("DELETE FROM pitfalls WHERE id=?", id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (sp *Super) RecordPitfallHits(ids []string) {
	if sp == nil || sp.db == nil || len(ids) == 0 {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := sp.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, err := tx.Exec("UPDATE pitfalls SET hits=hits+1, last_hit_at=? WHERE id=?", now, id); err != nil {
			return
		}
	}
	_ = tx.Commit()
}

func pitfallHasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// exactRecallPhraseHit reports whether query explicitly matches a standalone
// phrase in recall_terms (comma/semicolon/pipe/newline delimited, or the entire
// recall_terms string). Bare 1-2 char Han phrases are excluded so single Han
// 2-gram collisions cannot bypass the multi-term recall threshold.
func exactRecallPhraseHit(recallText string, queryTerms map[string]bool, queryLower string) bool {
	recallText = strings.TrimSpace(recallText)
	if recallText == "" {
		return false
	}
	phrases := strings.FieldsFunc(recallText, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == '|' || r == '\n' || r == '\r'
	})
	for _, raw := range phrases {
		ph := strings.ToLower(strings.TrimSpace(raw))
		if ph == "" {
			continue
		}
		phTerms := searchTerms(ph, false)
		if len(phTerms) == 0 {
			continue
		}
		if len(phTerms) == 1 && utf8.RuneCountInString(ph) <= 2 && pitfallHasHan(ph) {
			continue
		}
		if !strings.Contains(queryLower, ph) {
			continue
		}
		allInQuery := true
		for t := range phTerms {
			if !queryTerms[t] {
				allInQuery = false
				break
			}
		}
		if allInQuery {
			return true
		}
	}
	return false
}

func scorePitfall(p Pitfall, queryTerms map[string]bool, queryLower string) int {
	if !p.Enabled || len(queryTerms) == 0 {
		return 0
	}
	recallText := strings.TrimSpace(p.RecallTerms)
	recallTerms := searchTerms(recallText, false)
	sceneTerms := searchTerms(p.Scene, false)
	bodyTerms := searchTerms(p.Avoid+" "+p.Want, false)

	entryTerms := make(map[string]bool, len(recallTerms)+len(sceneTerms)+len(bodyTerms))
	for t := range recallTerms {
		entryTerms[t] = true
	}
	for t := range sceneTerms {
		entryTerms[t] = true
	}
	for t := range bodyTerms {
		entryTerms[t] = true
	}
	if len(entryTerms) == 0 {
		return 0
	}

	score := 0
	matched := 0
	for term := range queryTerms {
		switch {
		case recallTerms[term]:
			score += 3
			matched++
		case sceneTerms[term]:
			score += 2
			matched++
		case bodyTerms[term]:
			score++
			matched++
		}
	}
	exactRecall := exactRecallPhraseHit(recallText, queryTerms, queryLower)
	if exactRecall {
		score += 3
	}
	minHits := min(2, len(entryTerms))
	if !exactRecall && matched < minHits {
		return 0
	}
	return score
}

func selectTopPitfalls(pitfalls []Pitfall, query string, limit int) []Pitfall {
	if len(pitfalls) == 0 || limit <= 0 {
		return nil
	}
	queryTerms := searchTerms(query, false)
	if len(queryTerms) == 0 {
		return nil
	}
	queryLower := strings.ToLower(query)
	type scored struct {
		p     Pitfall
		score int
	}
	var hits []scored
	for _, p := range pitfalls {
		s := scorePitfall(p, queryTerms, queryLower)
		if s > 0 {
			hits = append(hits, scored{p: p, score: s})
		}
	}
	if len(hits) == 0 {
		return nil
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if (a.p.ProjectID != "") != (b.p.ProjectID != "") {
			return a.p.ProjectID != ""
		}
		if a.p.Hits != b.p.Hits {
			return a.p.Hits > b.p.Hits
		}
		if a.p.UpdatedAt != b.p.UpdatedAt {
			return a.p.UpdatedAt > b.p.UpdatedAt
		}
		return a.p.ID < b.p.ID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]Pitfall, len(hits))
	for i, h := range hits {
		out[i] = h.p
	}
	return out
}

func formatPitfallLine(p Pitfall) string {
	return fmt.Sprintf("- [%s] 避免: %s | 改为: %s", oneLine(p.Scene), oneLine(p.Avoid), oneLine(p.Want))
}

// --- Hub HTTP API ---

func (s *Server) superPitfallsList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	includeAll := q.Get("all") == "1" || q.Get("all") == "true"
	items, err := s.sup.ListPitfalls(q.Get("project_id"), includeAll)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"pitfalls": items})
}

func (s *Server) superPitfallsAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProjectID   string `json:"project_id"`
		Scene       string `json:"scene"`
		Avoid       string `json:"avoid"`
		Want        string `json:"want"`
		RecallTerms string `json:"recall_terms"`
		Terms       string `json:"terms"`
	}
	if !decode(w, r, &body) {
		return
	}
	terms := body.RecallTerms
	if terms == "" {
		terms = body.Terms
	}
	p, err := s.sup.AddPitfall(Pitfall{
		ProjectID:   body.ProjectID,
		Scene:       body.Scene,
		Avoid:       body.Avoid,
		Want:        body.Want,
		RecallTerms: terms,
	})
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, map[string]any{"ok": true, "pitfall": p})
}

func (s *Server) superPitfallsDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.sup.DeletePitfall(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, 404, map[string]string{"error": "pitfall not found"})
			return
		}
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "id": id})
}

// --- CLI ---

func cliPitfall(args []string) error {
	const usage = "usage: collie pitfall add|list|rm [flags]"
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println(usage)
		return nil
	}
	action := args[0]
	fs := flag.NewFlagSet("pitfall "+action, flag.ContinueOnError)
	switch action {
	case "add":
		var projectID, scene, avoid, want, terms string
		fs.StringVar(&projectID, "project-id", "", "optional project ID (empty for global)")
		fs.StringVar(&scene, "scene", "", "situation or trigger scene")
		fs.StringVar(&avoid, "avoid", "", "what to avoid")
		fs.StringVar(&want, "want", "", "preferred alternative")
		fs.StringVar(&terms, "terms", "", "optional extra recall terms")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("unexpected argument %q", fs.Arg(0))
		}
		out, err := cliCall("POST", "/api/super/pitfalls", map[string]any{
			"project_id":   projectID,
			"scene":        scene,
			"avoid":        avoid,
			"want":         want,
			"recall_terms": terms,
		})
		if err == nil {
			printResult(out)
		}
		return err
	case "list", "ls":
		var projectID string
		var all bool
		fs.StringVar(&projectID, "project-id", "", "filter by project ID (includes global)")
		fs.BoolVar(&all, "all", false, "include disabled pitfalls")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("unexpected argument %q", fs.Arg(0))
		}
		q := url.Values{}
		if projectID != "" {
			q.Set("project_id", projectID)
		}
		if all {
			q.Set("all", "1")
		}
		return cliDiagnostics("/api/super/pitfalls", q)
	case "rm", "delete":
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: collie pitfall rm <id>")
		}
		id := fs.Arg(0)
		out, err := cliCall("POST", "/api/super/pitfalls/"+url.PathEscape(id)+"/delete", map[string]any{})
		if err == nil {
			printResult(out)
		}
		return err
	default:
		return fmt.Errorf("unknown pitfall action %q (%s)", action, usage)
	}
}
