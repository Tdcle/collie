package collie

import (
	"errors"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

type ProjectMemoryHit struct {
	ProjectMemoryKey
	Rev             int64    `json:"rev"`
	RevisionID      string   `json:"rev_id"`
	SourceTaskID    string   `json:"source_task_id,omitempty"`
	SourceAttemptID string   `json:"source_attempt_id,omitempty"`
	Evidence        []string `json:"evidence_refs,omitempty"`
	Snippet         string   `json:"snippet"`
	Paragraph       int      `json:"paragraph"`
	Score           float64  `json:"score"`
}

var paragraphBreak = regexp.MustCompile(`\r?\n[ \t]*\r?\n(?:[ \t]*\r?\n)*`)

// Adjacent Han pairs support queries inside unsegmented Chinese text. Index
// individual Han characters as well so a one-character query is meaningful.
func searchTerms(s string, index bool) map[string]bool {
	terms := map[string]bool{}
	var word []rune
	var previous rune
	flush := func() {
		if len(word) > 0 {
			terms[string(word)] = true
			word = word[:0]
		}
	}
	hanRun := 0
	for _, r := range strings.ToLower(s) + " " {
		if unicode.Is(unicode.Han, r) {
			flush()
			if index {
				terms[string(r)] = true
			}
			if hanRun > 0 {
				terms[string([]rune{previous, r})] = true
			}
			previous = r
			hanRun++
			continue
		}
		if hanRun == 1 {
			terms[string(previous)] = true
		}
		hanRun = 0
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			word = append(word, r)
		} else {
			flush()
		}
	}
	return terms
}

func (sp *Super) SearchProjectMemory(project, query string, limit int, archive bool) ([]ProjectMemoryHit, error) {
	if !memoryComponent.MatchString(project) || limit < 1 {
		return nil, errors.New("valid project_id and positive limit required")
	}
	terms := searchTerms(query, false)
	if len(terms) == 0 {
		return nil, errors.New("query must contain search terms")
	}
	docs, err := sp.ProjectMemoryDocs(project, archive)
	if err != nil {
		return nil, err
	}
	hits := []ProjectMemoryHit{}
	for _, d := range docs {
		for i, part := range paragraphBreak.Split(d.Content, -1) {
			snippet := strings.TrimSpace(part)
			indexed := searchTerms(snippet, true)
			matched := 0
			for term := range terms {
				if indexed[term] {
					matched++
				}
			}
			if matched*2 < len(terms) {
				continue
			}
			hits = append(hits, ProjectMemoryHit{
				ProjectMemoryKey: d.ProjectMemoryKey, Rev: d.Rev, RevisionID: d.RevisionID,
				SourceTaskID: d.SourceTaskID, SourceAttemptID: d.SourceAttemptID, Evidence: d.Evidence,
				Snippet: snippet, Paragraph: i + 1, Score: float64(matched) / float64(len(terms)),
			})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	return hits[:min(limit, len(hits))], nil
}
