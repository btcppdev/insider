package insider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const DefaultTipAuthorPoolBPS = 2000

type TipPieceShare struct {
	PoolBPS *int `json:"pool_bps,omitempty"`
	// Empty means equal shares. Otherwise each author has a percentage of the pool.
	Weights map[string]int `json:"weights,omitempty"`
}
type TipSharePolicy struct {
	Version        int64                    `json:"version"`
	DefaultPoolBPS int                      `json:"default_pool_bps"`
	Pieces         map[string]TipPieceShare `json:"pieces"`
	UpdatedBy      string                   `json:"updated_by"`
	UpdatedByName  string                   `json:"updated_by_name"`
	UpdatedAt      time.Time                `json:"updated_at"`
}
type TipAuthorAllocation struct {
	PersonID   string `json:"person_id"`
	Weight     int    `json:"weight"`
	AmountSats int64  `json:"amount_sats"`
}
type TipAllocation struct {
	Basis         string                `json:"basis"`
	PolicyVersion int64                 `json:"policy_version"`
	PoolBPS       int                   `json:"pool_bps"`
	PoolSats      int64                 `json:"pool_sats"`
	Authors       []TipAuthorAllocation `json:"authors"`
}

func defaultTipSharePolicy() TipSharePolicy {
	return TipSharePolicy{DefaultPoolBPS: DefaultTipAuthorPoolBPS, Pieces: map[string]TipPieceShare{}}
}
func cloneTipSharePolicy(p TipSharePolicy) TipSharePolicy {
	raw, _ := json.Marshal(p)
	var next TipSharePolicy
	_ = json.Unmarshal(raw, &next)
	if next.Pieces == nil {
		next.Pieces = map[string]TipPieceShare{}
	}
	return next
}
func (p TipSharePolicy) PoolBPS(publicationID string) int {
	if piece, ok := p.Pieces[publicationID]; ok && piece.PoolBPS != nil {
		return *piece.PoolBPS
	}
	return p.DefaultPoolBPS
}
func validateTipWeights(authors []Author, weights map[string]int) error {
	if len(authors) == 0 || len(authors) > 20 {
		return errors.New("choose between one and twenty linked authors")
	}
	seen := map[string]bool{}
	total := 0
	for _, a := range authors {
		if a.PersonID == "" || seen[a.PersonID] {
			return errors.New("each byline must have a distinct linked bitcoin++ author")
		}
		seen[a.PersonID] = true
		if len(weights) > 0 {
			w, ok := weights[a.PersonID]
			if !ok || w < 0 || w > 10000 {
				return errors.New("review the tip split for the current authors")
			}
			total += w
		}
	}
	if len(weights) > 0 && (len(weights) != len(authors) || total != 10000) {
		return errors.New("author shares of the pool must add up to 100%")
	}
	return nil
}

// Whole-satoshi pool, with largest-remainder allocation and stable ID tie breaks.
// Integer arithmetic ensures the author allocations sum exactly to the pool.
func (p TipSharePolicy) Allocate(publication *Publication, gross int64) (TipAllocation, error) {
	out := TipAllocation{Basis: "gross", PolicyVersion: p.Version, PoolBPS: p.PoolBPS(publication.ID)}
	if gross < MinimumTipSats || gross > MaximumTipSats || out.PoolBPS < 0 || out.PoolBPS > 10000 {
		return out, errors.New("invalid tip allocation")
	}
	weights := p.Pieces[publication.ID].Weights
	if err := validateTipWeights(publication.Authors, weights); err != nil {
		return out, err
	}
	out.PoolSats = gross * int64(out.PoolBPS) / 10000
	denominator := int64(10000)
	if len(weights) == 0 {
		denominator = int64(len(publication.Authors))
	}
	type remainder struct {
		index int
		value int64
		id    string
	}
	var rest []remainder
	var allocated int64
	authors := append([]Author(nil), publication.Authors...)
	sort.Slice(authors, func(i, j int) bool { return authors[i].PersonID < authors[j].PersonID })
	for _, a := range authors {
		weight := 1
		if len(weights) > 0 {
			weight = weights[a.PersonID]
		}
		numerator := out.PoolSats * int64(weight)
		amount := numerator / denominator
		rest = append(rest, remainder{len(out.Authors), numerator % denominator, a.PersonID})
		out.Authors = append(out.Authors, TipAuthorAllocation{PersonID: a.PersonID, Weight: weight, AmountSats: amount})
		allocated += amount
	}
	sort.Slice(rest, func(i, j int) bool {
		if rest[i].value != rest[j].value {
			return rest[i].value > rest[j].value
		}
		return rest[i].id < rest[j].id
	})
	for i := int64(0); i < out.PoolSats-allocated; i++ {
		out.Authors[rest[i].index].AmountSats++
	}
	return out, nil
}

func percentBPS(value string) (int, error) {
	value = strings.TrimSpace(value)
	parts := strings.Split(value, ".")
	if len(parts) > 2 || parts[0] == "" {
		return 0, errors.New("enter a percentage from 0 to 100 with at most two decimal places")
	}
	for _, c := range parts[0] {
		if c < '0' || c > '9' {
			return 0, errors.New("enter a percentage from 0 to 100")
		}
	}
	whole, err := strconv.Atoi(parts[0])
	if err != nil || whole > 100 {
		return 0, errors.New("enter a percentage from 0 to 100")
	}
	fraction := 0
	if len(parts) == 2 {
		if len(parts[1]) < 1 || len(parts[1]) > 2 {
			return 0, errors.New("use at most two decimal places")
		}
		for _, c := range parts[1] {
			if c < '0' || c > '9' {
				return 0, errors.New("invalid percentage")
			}
		}
		fraction, _ = strconv.Atoi(parts[1])
		if len(parts[1]) == 1 {
			fraction *= 10
		}
	}
	if whole*100+fraction > 10000 {
		return 0, errors.New("enter a percentage from 0 to 100")
	}
	return whole*100 + fraction, nil
}
func formatTipPercent(bps int) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", float64(bps)/100), "0"), ".")
}

func updateTipSharePolicy(current TipSharePolicy, user *User, expected int64, pub *Publication, id string, pool *int, weights map[string]int) (TipSharePolicy, error) {
	if user == nil || user.PersonID == "" || (id == "" && !user.IsAdmin()) || (id != "" && !user.CanEdit()) {
		return current, ErrEditorialForbidden
	}
	if current.Version != expected {
		return current, ErrEditorialConflict
	}
	if pool != nil && (*pool < 0 || *pool > 10000) {
		return current, errors.New("author pool must be between 0% and 100%")
	}
	next := cloneTipSharePolicy(current)
	if id == "" {
		if pool == nil || len(weights) > 0 {
			return current, errors.New("enter the default author pool percentage")
		}
		next.DefaultPoolBPS = *pool
	} else {
		if pub == nil {
			return current, ErrNotFound
		}
		if err := validateTipWeights(pub.Authors, weights); err != nil {
			return current, err
		}
		if pool == nil && len(weights) == 0 {
			delete(next.Pieces, id)
		} else {
			next.Pieces[id] = TipPieceShare{PoolBPS: pool, Weights: weights}
		}
	}
	next.Version++
	next.UpdatedBy = user.PersonID
	next.UpdatedByName = user.Name
	next.UpdatedAt = time.Now().UTC()
	return next, nil
}
func (s *MemoryStore) TipSharePolicy(context.Context) (TipSharePolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.tipShareHistory) == 0 {
		return defaultTipSharePolicy(), nil
	}
	return cloneTipSharePolicy(s.tipShareHistory[len(s.tipShareHistory)-1]), nil
}
func (s *MemoryStore) UpdateTipSharePolicy(_ context.Context, u *User, v int64, id string, pool *int, w map[string]int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := defaultTipSharePolicy()
	if len(s.tipShareHistory) > 0 {
		current = s.tipShareHistory[len(s.tipShareHistory)-1]
	}
	var pub *Publication
	for _, p := range s.publications {
		if p.ID == id {
			pub = p
			break
		}
	}
	next, err := updateTipSharePolicy(current, u, v, pub, id, pool, w)
	if err != nil {
		return err
	}
	s.tipShareHistory = append(s.tipShareHistory, cloneTipSharePolicy(next))
	return nil
}
func (s *PostgresStore) TipSharePolicy(ctx context.Context) (TipSharePolicy, error) {
	p := defaultTipSharePolicy()
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT settings FROM insider_tip_share_policy_history ORDER BY version DESC LIMIT 1`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	err = json.Unmarshal(raw, &p)
	return p, err
}
func (s *PostgresStore) UpdateTipSharePolicy(ctx context.Context, u *User, v int64, id string, pool *int, w map[string]int) error {
	if u == nil || (id == "" && !u.IsAdmin()) || (id != "" && !u.CanEdit()) {
		return ErrEditorialForbidden
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-tip-shares',0))`); err != nil {
		return err
	}
	current := defaultTipSharePolicy()
	var raw []byte
	err = tx.QueryRow(ctx, `SELECT settings FROM insider_tip_share_policy_history ORDER BY version DESC LIMIT 1`).Scan(&raw)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if len(raw) > 0 {
		if err = json.Unmarshal(raw, &current); err != nil {
			return err
		}
	}
	var pub *Publication
	if id != "" {
		pub, err = scanPublication(tx.QueryRow(ctx, publicationSelect+` WHERE id=$1::uuid FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
	}
	next, err := updateTipSharePolicy(current, u, v, pub, id, pool, w)
	if err != nil {
		return err
	}
	raw, err = json.Marshal(next)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_tip_share_policy_history(version,settings,changed_by,publication_id,changed_at) VALUES($1,$2,$3,$4,$5)`, next.Version, raw, next.UpdatedBy, id, next.UpdatedAt)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
