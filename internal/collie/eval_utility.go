package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

type utilityRate struct {
	Bad int `json:"bad"`
	N   int `json:"n"`
}
type utilityPaths struct {
	utilityRate
	Items []string `json:"items,omitempty"`
}

func (r *utilityPaths) missing(item string) {
	r.Bad++
	if len(r.Items) < 5 {
		r.Items = append(r.Items, item)
	}
}

type exploreDay struct {
	Project string `json:"project"`
	Day     string `json:"day"`
	P50     int    `json:"p50"`
	P90     int    `json:"p90"`
	N       int    `json:"n"`
}
type noiseDoc struct {
	Project string `json:"project"`
	Doc     string `json:"doc"`
	Rev     int64  `json:"rev"`
	Miss    int    `json:"miss"`
}
type memoryUtility struct {
	Zombie30 utilityPaths `json:"zombie30"`
	First    struct {
		Complete int `json:"complete"`
		Cut      int `json:"cut"`
		N        int `json:"n"`
	} `json:"first"`
	Explore  []exploreDay `json:"explore"`
	Noise    []noiseDoc   `json:"noise"`
	Handover utilityRate  `json:"handover"`
	Rewrite7 int          `json:"rewrite7"`
	Dream    struct {
		Abnormal int `json:"abnormal"`
		Restored int `json:"restored"`
		Runs     int `json:"runs"`
	} `json:"dream"`
	Evidence struct {
		utilityPaths
		Unknown int `json:"unknown"`
	} `json:"evidence"`
}

func (u *memoryUtility) read(ctx context.Context, tx *sql.Tx, since, now int64) error {
	u.Explore = []exploreDay{}
	u.Noise = []noiseDoc{}
	err := tx.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM memory_obs WHERE kind='rewrite' AND at BETWEEN ?3 AND ?2),
 count(*) FILTER(WHERE kind='handover' AND data->>'Turns'=2),
 count(*) FILTER(WHERE kind='handover' AND data->>'Turns'=2 AND data->>'Bad'),
 count(*) FILTER(WHERE kind='dream'),
 count(*) FILTER(WHERE kind='dream' AND data->>'Abnormal'),
 count(*) FILTER(WHERE kind='dream' AND data->>'Restored'>0)
 FROM memory_obs WHERE kind IN ('handover','dream') AND at BETWEEN ?1 AND ?2`,
		since, now, now-(7*24*time.Hour).Milliseconds()).Scan(&u.Rewrite7, &u.Handover.N, &u.Handover.Bad, &u.Dream.Runs, &u.Dream.Abnormal, &u.Dream.Restored)
	if err != nil {
		return err
	}
	if err = u.readNotes(ctx, tx, now); err != nil {
		return err
	}
	if err = u.readEvidence(ctx, tx, now); err != nil {
		return err
	}
	if err = u.readExplore(ctx, tx, since, now); err != nil {
		return err
	}
	return u.readPackets(ctx, tx, since, now)
}

func (u *memoryUtility) readExplore(ctx context.Context, tx *sql.Tx, since, now int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT coalesce(nullif(o.project,''),p.project_id,''),o.at,o.data
 FROM memory_obs o LEFT JOIN context_packets p ON p.packet_key='brief/'||substr(o.k,9) AND p.delivered_at>0
 WHERE o.kind='explore' AND o.at BETWEEN ? AND ? ORDER BY 1,2`, since, now)
	if err != nil {
		return err
	}
	defer rows.Close()
	var group exploreDay
	var steps []int
	flush := func() {
		if len(steps) > 0 {
			sort.Ints(steps)
			group.N = len(steps)
			group.P50 = steps[rank(group.N, .5)]
			group.P90 = steps[rank(group.N, .9)]
			u.Explore = append(u.Explore, group)
			steps = steps[:0]
		}
	}
	for rows.Next() {
		var project string
		var at int64
		var n int
		if err = rows.Scan(&project, &at, &n); err != nil {
			return err
		}
		if project == "" {
			continue
		}
		day := time.UnixMilli(at).Format(time.DateOnly)
		if group.Project != project || group.Day != day {
			flush()
			group = exploreDay{Project: project, Day: day}
		}
		steps = append(steps, n)
	}
	flush()
	return rows.Err()
}

func (u *memoryUtility) readPackets(ctx context.Context, tx *sql.Tx, since, now int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT p.first_turn,p.project_id,p.packet,
 CASE WHEN a.ended_at>0 THEN coalesce(o.data,'') ELSE '' END
 FROM context_packets p LEFT JOIN memory_obs o ON o.k=p.session_key AND o.kind='worker' AND o.project IN ('',p.project_id)
 LEFT JOIN task_attempts a ON a.attempt_id=substr(p.session_key,8) AND p.session_key LIKE 'worker/%'
 WHERE p.delivered_at>0 AND p.delivered_at BETWEEN ? AND ? AND p.packet->>'Match'='exact'
 AND (p.first_turn OR (o.k IS NOT NULL AND a.ended_at>0))
 ORDER BY p.delivered_at,p.rowid`, since, now)
	if err != nil {
		return err
	}
	defer rows.Close()
	streak := map[ContextSource]int{}
	for rows.Next() {
		var first bool
		var project, raw, worker string
		if err = rows.Scan(&first, &project, &raw, &worker); err != nil {
			return err
		}
		var p ContextPacket
		if json.Unmarshal([]byte(raw), &p) != nil {
			continue
		}
		if first {
			cut := len(p.Partial) > 0
			for _, r := range p.Reasons {
				cut = cut || strings.Contains(r, "budget:")
			}
			if cut {
				u.First.Cut++
			} else if len(p.Sources) > 0 {
				u.First.Complete++
			}
		}
		var a workerObservation
		if worker == "" || json.Unmarshal([]byte(worker), &a) != nil || a.First == 0 || len(a.Paths) == 0 {
			continue
		}
		// BuildContext can drop Evidence independently of the document. Match
		// only the actual evidence lines in the acknowledged, pinned revision.
		refs := map[string][]string{}
		for line := range strings.SplitSeq(p.Text, "\n") {
			if rest, ok := strings.CutPrefix(line, "Evidence ("); ok {
				if doc, ref, ok := strings.Cut(rest, "): "); ok {
					refs[doc] = append(refs[doc], ref)
				}
			}
		}
		for _, src := range p.Sources {
			if src.ProjectID != project || src.Rev <= 0 {
				continue
			}
			valid, hit := false, false
			for _, ref := range refs[src.Layer+"/"+src.Slug] {
				name := observedPath(a.Cwd, evidencePath(ref))
				if name == "" {
					continue
				}
				valid = true
				hit = hit || a.Paths[name]
			}
			if hit {
				delete(streak, src)
			} else if valid && !a.Gap {
				streak[src]++
			}
		}
	}
	u.First.N = u.First.Complete + u.First.Cut
	for src, n := range streak {
		if n >= 10 {
			u.Noise = append(u.Noise, noiseDoc{src.ProjectID, src.Layer + "/" + src.Slug, src.Rev, n})
		}
	}
	sort.Slice(u.Noise, func(i, j int) bool {
		a, b := u.Noise[i], u.Noise[j]
		if a.Miss != b.Miss {
			return a.Miss > b.Miss
		}
		if a.Project != b.Project {
			return a.Project < b.Project
		}
		if a.Doc != b.Doc {
			return a.Doc < b.Doc
		}
		return a.Rev < b.Rev
	})
	return rows.Err()
}
