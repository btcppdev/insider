package insider

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Templates deliberately contain writing/distribution defaults only. Identity,
// access grants, schedules, approvals and delivery history belong to each issue.
type TemplateContent struct {
	Title          string            `json:"title"`
	Subtitle       string            `json:"subtitle"`
	Markdown       string            `json:"markdown"`
	Kind           ContentKind       `json:"kind"`
	Series         PublicationSeries `json:"series"`
	Access         AccessLevel       `json:"access"`
	AccessReason   string            `json:"access_reason"`
	Tags           []string          `json:"tags"`
	CoverURL       string            `json:"cover_url"`
	CoverAlt       string            `json:"cover_alt"`
	Destinations   []Destination     `json:"destinations"`
	XFormat        string            `json:"x_format"`
	XCoverPosition string            `json:"x_cover_position"`
	EmailStreams   []string          `json:"email_streams"`
	EmailSubject   string            `json:"email_subject"`
	EmailPreview   string            `json:"email_preview"`
}

type PublicationTemplate struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Content     TemplateContent `json:"content"`
	OwnerID     string          `json:"owner_id"`
	Version     int64           `json:"version"`
	Archived    bool            `json:"archived"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

func templateContent(p *Publication) TemplateContent {
	return TemplateContent{Title: p.Title, Subtitle: p.Dek, Markdown: p.Markdown, Kind: p.Kind, Series: p.Series, Access: p.Access, AccessReason: p.AccessReason,
		Tags: append([]string{}, p.Tags...), CoverURL: p.CoverURL, CoverAlt: p.CoverAlt, Destinations: append([]Destination{}, p.Destinations...), XFormat: p.XFormat, XCoverPosition: p.XCoverPosition,
		EmailStreams: append([]string{}, p.EmailStreams...), EmailSubject: p.EmailSubject, EmailPreview: p.EmailPreview}
}

func (c TemplateContent) Draft(user *User) *Publication {
	return &Publication{Title: c.Title, Dek: c.Subtitle, Markdown: c.Markdown, HTML: string(RenderMarkdown(c.Markdown)), Kind: c.Kind,
		Status: StatusDraft, Series: c.Series, Access: c.Access, AccessReason: c.AccessReason, Tags: append([]string{}, c.Tags...),
		CoverURL: c.CoverURL, CoverAlt: c.CoverAlt, Destinations: append([]Destination{}, c.Destinations...), XFormat: c.XFormat, XCoverPosition: c.XCoverPosition,
		EmailStreams: append([]string{}, c.EmailStreams...), EmailSubject: c.EmailSubject, EmailPreview: c.EmailPreview, Authors: []Author{user.Author}}
}

func (t *PublicationTemplate) Validate() error {
	t.Name, t.Description = strings.TrimSpace(t.Name), strings.TrimSpace(t.Description)
	if t.Name == "" || len(t.Name) > 200 || len(t.Description) > 2000 {
		return errors.New("give the template a name of at most 200 characters and a description of at most 2,000 characters")
	}
	if t.Content.Kind != KindArticle && t.Content.Kind != KindPost {
		return errors.New("templates support articles and short posts")
	}
	if len(t.Content.Markdown) > 512<<10 {
		return errors.New("template content is too large")
	}
	p := t.Content.Draft(&User{Author: Author{PersonID: "template-validation", Name: "Template"}})
	p.Slug = "template"
	return p.Validate()
}
func (t *PublicationTemplate) CanManage(user *User) bool {
	return user != nil && user.CanReport() && (user.CanEdit() || user.PersonID == t.OwnerID)
}
func clonePublicationTemplate(t *PublicationTemplate) *PublicationTemplate {
	if t == nil {
		return nil
	}
	copy := *t
	copy.Content = templateContent(t.Content.Draft(&User{}))
	return &copy
}

func checkTemplateSave(old, next *PublicationTemplate, user *User, expected int64) error {
	if user == nil || !user.CanReport() || user.PersonID == "" {
		return ErrEditorialForbidden
	}
	if old != nil {
		if !old.CanManage(user) {
			return ErrEditorialForbidden
		}
		if old.Version != expected {
			return ErrEditorialConflict
		}
		next.OwnerID, next.CreatedAt = old.OwnerID, old.CreatedAt
	} else {
		if expected != 0 {
			return ErrEditorialConflict
		}
		next.OwnerID, next.CreatedAt = user.PersonID, time.Now().UTC()
	}
	next.Version, next.UpdatedAt = expected+1, time.Now().UTC()
	return next.Validate()
}

func (s *MemoryStore) PublicationTemplates(_ context.Context) ([]*PublicationTemplate, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := []*PublicationTemplate{}
	for _, t := range s.publicationTemplates {
		result = append(result, clonePublicationTemplate(t))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].UpdatedAt.After(result[j].UpdatedAt) })
	return result, nil
}
func (s *MemoryStore) PublicationTemplate(_ context.Context, id string) (*PublicationTemplate, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t := s.publicationTemplates[id]
	if t == nil {
		return nil, ErrNotFound
	}
	return clonePublicationTemplate(t), nil
}
func (s *MemoryStore) SavePublicationTemplate(_ context.Context, t *PublicationTemplate, user *User, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.publicationTemplates[t.ID]
	if t.ID != "" && old == nil {
		return ErrNotFound
	}
	if err := checkTemplateSave(old, t, user, expected); err != nil {
		return err
	}
	if s.publicationTemplates == nil {
		s.publicationTemplates = map[string]*PublicationTemplate{}
	}
	if t.ID == "" {
		t.ID = randomUUID()
	}
	s.publicationTemplates[t.ID] = clonePublicationTemplate(t)
	return nil
}

const publicationTemplateSelect = `SELECT id::text,name,description,content,owner_id,version,archived,created_at,updated_at FROM insider_publication_templates`

func scanPublicationTemplate(row rowScanner) (*PublicationTemplate, error) {
	t := new(PublicationTemplate)
	var content []byte
	err := row.Scan(&t.ID, &t.Name, &t.Description, &content, &t.OwnerID, &t.Version, &t.Archived, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err = json.Unmarshal(content, &t.Content); err != nil {
		return nil, err
	}
	return t, nil
}
func (s *PostgresStore) PublicationTemplates(ctx context.Context) ([]*PublicationTemplate, error) {
	rows, err := s.pool.Query(ctx, publicationTemplateSelect+` ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []*PublicationTemplate{}
	for rows.Next() {
		t, err := scanPublicationTemplate(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, t)
	}
	return result, rows.Err()
}
func (s *PostgresStore) PublicationTemplate(ctx context.Context, id string) (*PublicationTemplate, error) {
	return scanPublicationTemplate(s.pool.QueryRow(ctx, publicationTemplateSelect+` WHERE id=$1::uuid`, id))
}
func (s *PostgresStore) SavePublicationTemplate(ctx context.Context, t *PublicationTemplate, user *User, expected int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var old *PublicationTemplate
	if t.ID != "" {
		old, err = scanPublicationTemplate(tx.QueryRow(ctx, publicationTemplateSelect+` WHERE id=$1::uuid FOR UPDATE`, t.ID))
		if err != nil {
			return err
		}
	}
	if err = checkTemplateSave(old, t, user, expected); err != nil {
		return err
	}
	body, _ := json.Marshal(t.Content)
	if old == nil {
		err = tx.QueryRow(ctx, `INSERT INTO insider_publication_templates(name,description,content,owner_id,archived) VALUES($1,$2,$3::jsonb,$4,$5) RETURNING id::text,created_at,updated_at`, t.Name, t.Description, body, t.OwnerID, t.Archived).Scan(&t.ID, &t.CreatedAt, &t.UpdatedAt)
	} else {
		_, err = tx.Exec(ctx, `UPDATE insider_publication_templates SET name=$2,description=$3,content=$4::jsonb,version=$5,archived=$6,updated_at=$7 WHERE id=$1::uuid`, t.ID, t.Name, t.Description, body, t.Version, t.Archived, t.UpdatedAt)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
