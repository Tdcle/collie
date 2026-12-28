package collie

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"time"
)

var evidenceLine = regexp.MustCompile(`(?i)(?:#L\d+(?:-L?\d+)?|:\d+(?::\d+|-\d+)?)$`)

// Proposals also carry commit IDs, task references, URLs and free text.
// Treat ambiguous references as unknown, never as missing files.
func evidencePath(ref string) string {
	p := evidenceLine.ReplaceAllString(slashPath(strings.Trim(strings.TrimSpace(ref), "`")), "")
	if p == "" || len(p) > 4096 || strings.ContainsAny(p, "\n\r\x00*?<>|#") || strings.Contains(p, "://") || strings.HasPrefix(p, "//") {
		return ""
	}
	if strings.Contains(p, ":") && !isWindowsPath(p) {
		return ""
	}
	if strings.HasPrefix(p, "git/") || strings.HasPrefix(p, "task/") || strings.HasPrefix(p, "audit/") {
		return ""
	}
	if !strings.Contains(p, "/") && path.Ext(p) == "" && p != "Makefile" && p != "Dockerfile" {
		return ""
	}
	if p == ".." || strings.HasPrefix(p, "../") || strings.Contains(p, "/../") {
		return ""
	}
	return path.Clean(p)
}

const evidenceTTL = time.Hour
const evidenceRefsSQL = `SELECT d.project_id,d.layer||'/'||d.slug,r.rev_id||'/'||j.key,j.value,coalesce(o.data,0),coalesce(o.at,0)
 FROM project_memory_docs d JOIN project_memory_revisions r
 ON (r.project_id,r.layer,r.slug,r.new_rev)=(d.project_id,d.layer,d.slug,d.rev)
 JOIN project_memory_proposals p ON p.proposal_id=r.proposal_id
 JOIN json_each(p.evidence_refs) j
 LEFT JOIN memory_obs o ON o.k='evidence/'||r.rev_id||'/'||j.key
 WHERE j.type='text' ORDER BY d.project_id,d.layer,d.slug,j.key`

type evidenceRef struct {
	project, doc, key, ref string
	status                 int
	at                     int64
}

func evidenceRefs(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) ([]evidenceRef, error) {
	rows, err := db.QueryContext(ctx, evidenceRefsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var refs []evidenceRef
	for rows.Next() {
		var v evidenceRef
		if err := rows.Scan(&v.project, &v.doc, &v.key, &v.ref, &v.status, &v.at); err != nil {
			return nil, err
		}
		refs = append(refs, v)
	}
	return refs, rows.Err()
}

func (u *memoryUtility) readEvidence(ctx context.Context, tx *sql.Tx, now int64) error {
	refs, err := evidenceRefs(ctx, tx)
	if err != nil {
		return err
	}
	for _, v := range refs {
		if v.at < now-evidenceTTL.Milliseconds() || v.status != 200 && v.status != 404 {
			u.Evidence.Unknown++
			continue
		}
		u.Evidence.N++
		if v.status == 404 {
			u.Evidence.missing(v.doc + ":" + v.ref)
		}
	}
	return nil
}

// Never keep a database cursor open during filesystem or tunnel calls.
// Refresh a little before expiry. A bounded pass leaves unprobed rows unknown.
func (sp *Super) refreshEvidence(parent context.Context) error {
	refs, err := evidenceRefs(parent, sp.readDB())
	if err != nil || len(refs) == 0 {
		return err
	}
	projects := map[string]*Project{}
	for _, p := range sp.s.snapshotProjects() {
		projects[p.ID] = p
	}
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	type target struct{ project, path string }
	checked := map[target]int{}
	for _, v := range refs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Since(time.UnixMilli(v.at)) < evidenceTTL-inventoryInterval {
			continue
		}
		dst := target{v.project, evidencePath(v.ref)}
		status, ok := checked[dst]
		if !ok {
			status = sp.s.probeEvidence(ctx, projects[v.project], dst.path)
			checked[dst] = status
		}
		sp.observe("evidence", v.key, time.Now().UnixMilli(), status)
	}
	return nil
}

func (s *Server) probeEvidence(ctx context.Context, p *Project, name string) int {
	if p == nil || name == "" || p.Cwd == "" || p.HostApp != "" {
		return 0
	}
	full := name
	if !path.IsAbs(name) && !isWindowsPath(name) && !strings.HasPrefix(name, "~/") {
		full = path.Join(slashPath(p.Cwd), name)
	}
	if p.Machine == "" {
		local := s.expand(full)
		if !validFileName(full, local) {
			return 0
		}
		f, err := openBoundFile(local, append([]string{s.home, p.Cwd}, p.Roots...), false)
		if os.IsNotExist(err) {
			return 404
		}
		if err != nil {
			return 0
		}
		f.Close()
		return 200
	}
	if s.fleet == nil {
		return 0
	}
	client, err := s.fleet.Client(p.Machine)
	if err != nil {
		return 0
	}
	q := url.Values{"path": {full}, "meta": {"1"}, "project_root": {p.Cwd}}
	for _, root := range p.Roots {
		q.Add("project_root", root)
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/api/file?"+q.Encode(), nil)
	if err != nil {
		return 0
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	return resp.StatusCode
}
