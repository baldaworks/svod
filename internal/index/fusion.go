package index

import "sort"

// CandidateLimit bounds the lists passed to Knowl's reciprocal-rank fusion.
func CandidateLimit(limit int) int { return min(100, max(20, 4*limit)) }

// Fuse adapts Knowl's hybrid.Fuse to path identity and carries the winning
// semantic snippet when both channels returned the page.
func Fuse(c Candidates, limit int) []Candidate {
	const rankConstant = 60
	scores := make(map[string]float64, len(c.Lexical)+len(c.Semantic))
	matches := make(map[string]Candidate, len(c.Lexical)+len(c.Semantic))
	for _, channel := range [][]Candidate{c.Lexical, c.Semantic} {
		seen := make(map[string]bool, len(channel))
		for rank, match := range channel {
			if match.Path == "" || seen[match.Path] {
				continue
			}
			seen[match.Path] = true
			scores[match.Path] += 1 / float64(rankConstant+rank+1)
			matches[match.Path] = match
		}
	}
	ordered := make([]Candidate, 0, len(matches))
	for _, match := range matches {
		ordered = append(ordered, match)
	}
	sort.Slice(ordered, func(i, j int) bool {
		left, right := ordered[i].Path, ordered[j].Path
		if scores[left] != scores[right] {
			return scores[left] > scores[right]
		}
		return left < right
	})
	return ordered[:min(limit, len(ordered))]
}
