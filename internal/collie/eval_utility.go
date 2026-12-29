package collie

import (
	"context"
	"database/sql"
	"sort"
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

type memoryUtility struct {
	Zombie30 utilityPaths `json:"zombie30"`
	Explore  []exploreDay `json:"explore"`
	Handover utilityRate  `json:"handover"`
	Rewrite7 int          `json:"rewrite7"`
	Dream    struct {
		Abnormal int `json:"abnormal"`
		Restored int `json:"restored"`
		Runs     int `json:"runs"`
	} `json:"dream"`
}

func (u *memoryUtility) read(ctx context.Context, tx *sql.Tx, since, now int64) error {
	u.Explore = []exploreDay{}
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
	return u.readExplore(ctx, tx, since, now)
}

func (u *memoryUtility) readExplore(ctx context.Context, tx *sql.Tx, since, now int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT coalesce(nullif(o.project,''),t.project_id,''),o.at,o.data
 FROM memory_obs o
 LEFT JOIN task_attempts a ON a.attempt_id=substr(o.k,9)
 LEFT JOIN tasks t ON t.task_id=a.task_id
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
