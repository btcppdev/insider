package insider

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

type tipShareAuthorRow struct {
	Name, PersonID, Percent string
	ExampleSats             int64
}
type tipSharePieceRow struct {
	ID, Title, Percent string
	Custom             bool
}
type tipSharePage struct {
	AuthorsKey, Version                                   string
	Policy                                                TipSharePolicy
	Piece                                                 *Publication
	DefaultPercent, PoolPercent, EffectivePercent, Action string
	Authors                                               []tipShareAuthorRow
	Pieces                                                []tipSharePieceRow
}

func (s *Server) tipShareAccess(w http.ResponseWriter, r *http.Request) *User {
	u := s.requireWriter(w, r)
	if u == nil {
		return nil
	}
	if (r.PathValue("id") == "" && !u.IsAdmin()) || (r.PathValue("id") != "" && !u.CanEdit()) {
		http.Error(w, "Tip settings require an administrator; piece overrides require an editor.", http.StatusForbidden)
		return nil
	}
	return u
}
func (s *Server) tipShareSettings(w http.ResponseWriter, r *http.Request) {
	u := s.tipShareAccess(w, r)
	if u == nil {
		return
	}
	s.renderTipShareSettings(w, r, u, "")
}
func (s *Server) renderTipShareSettings(w http.ResponseWriter, r *http.Request, u *User, message string) {
	p, err := s.store.TipSharePolicy(r.Context())
	if err != nil {
		s.internalError(w, err)
		return
	}
	view := &tipSharePage{Policy: p, DefaultPercent: formatTipPercent(p.DefaultPoolBPS), Action: r.URL.Path, Version: strconv.FormatInt(p.Version, 10)}
	id := r.PathValue("id")
	if id != "" {
		pub, err := s.store.GetByID(r.Context(), id)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		view.Piece = pub
		view.AuthorsKey = tipShareAuthorsKey(pub.Authors)
		piece := p.Pieces[id]
		if piece.PoolBPS != nil {
			view.PoolPercent = formatTipPercent(*piece.PoolBPS)
		}
		view.EffectivePercent = formatTipPercent(p.PoolBPS(id))
		example, allocationErr := p.Allocate(pub, 1000)
		exampleByAuthor := map[string]int64{}
		if allocationErr != nil && message == "" {
			message = allocationErr.Error() + ". Save an updated split before accepting more tips."
		}
		for _, a := range example.Authors {
			exampleByAuthor[a.PersonID] = a.AmountSats
		}
		for _, a := range pub.Authors {
			percent := ""
			if weight, ok := piece.Weights[a.PersonID]; ok {
				percent = formatTipPercent(weight)
			}
			view.Authors = append(view.Authors, tipShareAuthorRow{Name: a.Name, PersonID: a.PersonID, Percent: percent, ExampleSats: exampleByAuthor[a.PersonID]})
		}
	} else {
		publications, err := s.store.List(r.Context(), true)
		if err != nil {
			s.internalError(w, err)
			return
		}
		for _, pub := range publications {
			if pub.Kind == KindDigest || !pub.hasLinkedAuthors() {
				continue
			}
			_, custom := p.Pieces[pub.ID]
			view.Pieces = append(view.Pieces, tipSharePieceRow{ID: pub.ID, Title: pub.Title, Percent: formatTipPercent(p.PoolBPS(pub.ID)), Custom: custom})
		}
	}
	if r.Method == http.MethodPost && message != "" {
		view.Version = r.FormValue("version")
		if id == "" {
			view.DefaultPercent = r.FormValue("pool_percent")
		} else {
			view.PoolPercent = r.FormValue("pool_percent")
			for i := range view.Authors {
				view.Authors[i].Percent = r.FormValue("author_" + view.Authors[i].PersonID)
			}
		}
	}
	s.render(w, r, "tip_shares.tmpl", pageData{Title: "Tip shares · Insider", User: u, TipSharePage: view, Notice: r.URL.Query().Get("notice"), FormError: message})
}
func (s *Server) saveTipShareSettings(w http.ResponseWriter, r *http.Request) {
	u := s.tipShareAccess(w, r)
	if u == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if !s.validCSRF(r) {
		http.Error(w, "invalid CSRF token", 400)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid settings", 400)
		return
	}
	version, err := strconv.ParseInt(r.FormValue("version"), 10, 64)
	if err != nil || version < 0 {
		http.Error(w, "invalid settings version", 400)
		return
	}
	id := r.PathValue("id")
	if id != "" {
		pub, e := s.store.GetByID(r.Context(), id)
		if e != nil {
			http.NotFound(w, r)
			return
		}
		if r.FormValue("authors_key") != tipShareAuthorsKey(pub.Authors) {
			http.Error(w, "The article byline changed. Reload before changing author shares.", 409)
			return
		}
	}
	var pool *int
	var weights map[string]int
	if r.FormValue("action") != "reset" || id == "" {
		value := strings.TrimSpace(r.FormValue("pool_percent"))
		if value != "" || id == "" {
			v, e := percentBPS(value)
			if e != nil {
				s.renderTipShareSettings(w, r, u, e.Error())
				return
			}
			pool = &v
		}
		if id != "" {
			pub, e := s.store.GetByID(r.Context(), id)
			if e != nil {
				http.NotFound(w, r)
				return
			}
			weights, e = parseTipAuthorWeights(r, pub.Authors)
			if e != nil {
				s.renderTipShareSettings(w, r, u, e.Error())
				return
			}
		}
	}
	err = s.store.UpdateTipSharePolicy(r.Context(), u, version, id, pool, weights)
	if err != nil {
		if errors.Is(err, ErrEditorialForbidden) {
			http.Error(w, "forbidden", 403)
			return
		}
		if errors.Is(err, ErrEditorialConflict) {
			http.Error(w, "Tip settings changed in another window. Reload before saving.", 409)
			return
		}
		if errors.Is(err, ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.renderTipShareSettings(w, r, u, err.Error())
		return
	}
	http.Redirect(w, r, r.URL.Path+"?notice="+url.QueryEscape("Tip shares saved. Existing invoices and earnings keep their original split."), 303)
}

func tipShareAuthorsKey(authors []Author) string {
	ids := make([]string, 0, len(authors))
	for _, a := range authors {
		ids = append(ids, a.PersonID)
	}
	sort.Strings(ids)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(ids, "\x00"))))
}
func parseTipAuthorWeights(r *http.Request, authors []Author) (map[string]int, error) {
	weights := map[string]int{}
	var blanks []string
	sum := 0
	valid := map[string]bool{}
	for _, a := range authors {
		key := "author_" + a.PersonID
		valid[key] = true
		values := r.PostForm[key]
		if len(values) > 1 {
			return nil, errors.New("duplicate author percentage")
		}
		value := strings.TrimSpace(r.FormValue(key))
		if value == "" {
			blanks = append(blanks, a.PersonID)
			continue
		}
		bps, err := percentBPS(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", a.Name, err)
		}
		weights[a.PersonID] = bps
		sum += bps
	}
	for key := range r.PostForm {
		if strings.HasPrefix(key, "author_") && !valid[key] {
			return nil, errors.New("the byline changed; reload before setting author shares")
		}
	}
	if len(weights) == 0 {
		return nil, nil
	}
	if sum > 10000 || len(blanks) == 0 && sum != 10000 {
		return nil, errors.New("author shares of the pool must add up to 100%")
	}
	sort.Strings(blanks)
	for i, id := range blanks {
		weight := (10000 - sum) / len(blanks)
		if i < (10000-sum)%len(blanks) {
			weight++
		}
		weights[id] = weight
	}
	return weights, nil
}
