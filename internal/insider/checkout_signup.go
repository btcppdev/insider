package insider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const checkoutSignupLifetime = 30 * time.Minute

var errCheckoutSignupThrottled = errors.New("please wait a minute before requesting another email")

// CheckoutSignup binds a mailbox proof to a checkout choice. It grants neither
// paid access nor newsletter consent. Prices are always resolved by the server.
type CheckoutSignup struct {
	TokenHash                                                      []byte
	SubscriberID, RequestID, ArticleSlug, ReturnTo, Term, Provider string
	Recurring                                                      bool
	AmountCents                                                    int64
	CreatedAt, ExpiresAt                                           time.Time
	ConsumedAt                                                     *time.Time
}

func (s *CheckoutSignup) validate() error {
	if s == nil || len(s.TokenHash) != sha256.Size || s.SubscriberID == "" || !validTipID(s.RequestID) ||
		s.ReturnTo != checkoutReturn(s.ReturnTo) || (s.Provider != "stripe" && s.Provider != "opennode") ||
		(s.ArticleSlug == "" && s.Term != "monthly" && s.Term != "annual") ||
		(s.ArticleSlug != "" && (s.Term != "" || s.ReturnTo != "/p/"+s.ArticleSlug || s.Recurring)) ||
		(s.Recurring && s.Provider != "stripe") || !s.ExpiresAt.After(s.CreatedAt) || s.ConsumedAt != nil || s.AmountCents <= 0 {
		return errors.New("invalid checkout signup")
	}
	return nil
}

func cloneCheckoutSignup(s *CheckoutSignup) *CheckoutSignup {
	if s == nil {
		return nil
	}
	c := *s
	c.TokenHash = append([]byte(nil), s.TokenHash...)
	if s.ConsumedAt != nil {
		at := *s.ConsumedAt
		c.ConsumedAt = &at
	}
	return &c
}

func (s *MemoryStore) SaveCheckoutSignup(_ context.Context, signup *CheckoutSignup) error {
	if err := signup.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.subscribers[signup.SubscriberID]
	if sub == nil || sub.Email == "" {
		return ErrNotFound
	}
	if _, deleted := s.accountDeletions[sub.PersonID]; deleted {
		return ErrAccountDeleted
	}
	for _, old := range s.checkoutSignups {
		if old.SubscriberID == signup.SubscriberID && old.CreatedAt.After(signup.CreatedAt.Add(-time.Minute)) {
			return errCheckoutSignupThrottled
		}
	}
	key := hex.EncodeToString(signup.TokenHash)
	if s.checkoutSignups[key] != nil {
		return errors.New("checkout signup already exists")
	}
	s.checkoutSignups[key] = cloneCheckoutSignup(signup)
	return nil
}

func (s *MemoryStore) CheckoutSignup(_ context.Context, hash []byte, now time.Time) (*CheckoutSignup, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.checkoutSignupLocked(hash, now)
}

func (s *MemoryStore) checkoutSignupLocked(hash []byte, now time.Time) (*CheckoutSignup, error) {
	signup := s.checkoutSignups[hex.EncodeToString(hash)]
	if signup == nil || !signup.ExpiresAt.After(now) {
		return nil, ErrNotFound
	}
	sub := s.subscribers[signup.SubscriberID]
	if sub == nil || sub.Email == "" {
		return nil, ErrNotFound
	}
	if _, deleted := s.accountDeletions[sub.PersonID]; deleted {
		return nil, ErrAccountDeleted
	}
	return cloneCheckoutSignup(signup), nil
}

func (s *MemoryStore) ConsumeCheckoutSignup(_ context.Context, hash []byte, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if closureEffective(s.serviceClosure, now) {
		return ErrServiceClosed
	}
	signup, err := s.checkoutSignupLocked(hash, now)
	if err != nil {
		return err
	}
	if signup.ConsumedAt != nil {
		return ErrNotFound
	}
	at := now.UTC()
	s.checkoutSignups[hex.EncodeToString(hash)].ConsumedAt = &at
	return nil
}

func (s *PostgresStore) SaveCheckoutSignup(ctx context.Context, signup *CheckoutSignup) error {
	if err := signup.validate(); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = lockLiveSubscriberTx(ctx, tx, signup.SubscriberID); err != nil {
		return err
	}
	var recent bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_checkout_signups WHERE subscriber_id=$1 AND created_at>$2)`, signup.SubscriberID, signup.CreatedAt.Add(-time.Minute)).Scan(&recent); err != nil {
		return err
	}
	if recent {
		return errCheckoutSignupThrottled
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_checkout_signups(token_hash,subscriber_id,request_id,article_slug,return_to,term,provider,recurring,created_at,expires_at,amount_cents) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, signup.TokenHash, signup.SubscriberID, signup.RequestID, signup.ArticleSlug, signup.ReturnTo, signup.Term, signup.Provider, signup.Recurring, signup.CreatedAt, signup.ExpiresAt, signup.AmountCents)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) CheckoutSignup(ctx context.Context, hash []byte, now time.Time) (*CheckoutSignup, error) {
	if len(hash) != sha256.Size {
		return nil, ErrNotFound
	}
	signup := &CheckoutSignup{TokenHash: append([]byte(nil), hash...)}
	err := s.pool.QueryRow(ctx, `SELECT c.subscriber_id::text,c.request_id,c.article_slug,c.return_to,c.term,c.provider,c.recurring,c.created_at,c.expires_at,c.consumed_at,c.amount_cents
	 FROM insider_checkout_signups c JOIN insider_subscribers s ON s.id=c.subscriber_id
	 WHERE c.token_hash=$1 AND c.expires_at>$2 AND s.email<>'' AND NOT EXISTS(SELECT 1 FROM insider_account_deletions d WHERE d.person_id=s.person_id)`, hash, now).Scan(&signup.SubscriberID, &signup.RequestID, &signup.ArticleSlug, &signup.ReturnTo, &signup.Term, &signup.Provider, &signup.Recurring, &signup.CreatedAt, &signup.ExpiresAt, &signup.ConsumedAt, &signup.AmountCents)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return signup, err
}

func (s *PostgresStore) ConsumeCheckoutSignup(ctx context.Context, hash []byte, now time.Time) error {
	signup, err := s.CheckoutSignup(ctx, hash, now)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = requireOpenServiceTx(ctx, tx, now); err != nil {
		return err
	}
	if err = lockLiveSubscriberTx(ctx, tx, signup.SubscriberID); err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `UPDATE insider_checkout_signups SET consumed_at=$2 WHERE token_hash=$1 AND consumed_at IS NULL AND expires_at>$2`, hash, now.UTC())
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}

func (s *CheckoutSignup) checkoutURL() string {
	// This URL only selects an offer. It cannot authorize a payment.
	values := s.offerValues()
	return "/checkout?" + values.Encode()
}

func (s *CheckoutSignup) description() string {
	if s.ArticleSlug != "" {
		return "Article access"
	}
	if s.Term == "monthly" {
		return "Monthly Insider membership"
	}
	return "Yearly Insider membership"
}
