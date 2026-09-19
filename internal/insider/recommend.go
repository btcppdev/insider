package insider

import (
	"context"
	"sort"
	"strings"
	"time"
)

func Recommend(ctx context.Context, store Store, current *Publication, limit int) ([]*Publication, error) {
	items, err := store.List(ctx, false)
	if err != nil {
		return nil, err
	}
	tags := make(map[string]bool, len(current.Tags))
	for _, tag := range current.Tags {
		tags[strings.ToLower(tag)] = true
	}
	type candidate struct {
		publication *Publication
		score       float64
	}
	candidates := make([]candidate, 0, len(items))
	for _, item := range items {
		if item.ID == current.ID {
			continue
		}
		score := 0.0
		for _, tag := range item.Tags {
			if tags[strings.ToLower(tag)] {
				score += 4
			}
		}
		for _, left := range current.Authors {
			for _, right := range item.Authors {
				if left.PersonID == right.PersonID {
					score += 2
				}
			}
		}
		if item.Kind == current.Kind {
			score++
		}
		age := time.Since(publicationTime(item)).Hours() / 24
		if age >= 0 {
			score += 1 / (1 + age/30)
		}
		candidates = append(candidates, candidate{item, score})
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	if limit > len(candidates) {
		limit = len(candidates)
	}
	result := make([]*Publication, 0, limit)
	for _, candidate := range candidates[:limit] {
		result = append(result, candidate.publication)
	}
	return result, nil
}
