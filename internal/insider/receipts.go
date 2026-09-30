package insider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type Receipt struct {
	ID                string
	ReceiptNumber     string
	SourceReference   string
	OrderPublicID     string
	PersonID          string
	BuyerEmail        string
	ProductCode       string
	ResourceID        string
	Description       string
	Provider          string
	ProviderReference string
	MerchantName      string
	AmountCents       int64
	TaxCents          int64
	SettledSats       int64
	Currency          string
	QuotedAt          time.Time
	PaidAt            time.Time
	AccessEndsAt      *time.Time
	CreatedAt         time.Time
	Adjustments       []ReceiptAdjustment
}

type ReceiptAdjustment struct {
	ID                     string
	AdjustmentNumber       string
	SourceReference        string
	ReceiptSourceReference string
	ReceiptID              string
	PersonID               string
	ProviderReference      string
	AmountCents            int64
	// Zero means the shared event did not include a Bitcoin amount.
	AmountSatoshis int64
	Currency       string
	Reason         string
	AdjustedAt     time.Time
	CreatedAt      time.Time
}

func (adjustment *ReceiptAdjustment) Validate() error {
	if adjustment == nil || strings.TrimSpace(adjustment.SourceReference) == "" || len(adjustment.SourceReference) > 255 ||
		strings.TrimSpace(adjustment.ReceiptSourceReference) == "" || strings.TrimSpace(adjustment.PersonID) == "" ||
		strings.TrimSpace(adjustment.ProviderReference) == "" || len(adjustment.ProviderReference) > 255 ||
		adjustment.AmountCents < 0 || (adjustment.AmountCents == 0 && adjustment.AmountSatoshis == 0) || adjustment.AmountSatoshis < 0 || adjustment.AmountSatoshis > 2_100_000_000_000_000 || adjustment.Currency != "USD" || adjustment.AdjustedAt.IsZero() {
		return errors.New("receipt adjustment facts are invalid")
	}
	return nil
}

func (receipt *Receipt) RefundedCents() int64 {
	var total int64
	for _, adjustment := range receipt.Adjustments {
		total += adjustment.AmountCents
	}
	return total
}

func (receipt *Receipt) NetPaidCents() int64 {
	if receipt == nil || receipt.RefundedCents() >= receipt.AmountCents {
		return 0
	}
	return receipt.AmountCents - receipt.RefundedCents()
}

func (receipt *Receipt) Validate() error {
	if receipt == nil || strings.TrimSpace(receipt.SourceReference) == "" || len(receipt.SourceReference) > 200 ||
		strings.TrimSpace(receipt.OrderPublicID) == "" || strings.TrimSpace(receipt.PersonID) == "" ||
		strings.TrimSpace(receipt.BuyerEmail) == "" || strings.TrimSpace(receipt.ProductCode) == "" ||
		strings.TrimSpace(receipt.Description) == "" || strings.TrimSpace(receipt.ProviderReference) == "" ||
		strings.TrimSpace(receipt.MerchantName) == "" || receipt.AmountCents <= 0 || receipt.TaxCents < 0 || receipt.TaxCents > receipt.AmountCents ||
		receipt.SettledSats < 0 || receipt.Currency != "USD" || receipt.QuotedAt.IsZero() || receipt.PaidAt.IsZero() ||
		(receipt.Provider != "stripe" && receipt.Provider != "opennode") {
		return errors.New("receipt payment facts are invalid")
	}
	return nil
}

func (store *MemoryStore) SaveReceipt(_ context.Context, receipt *Receipt) (bool, error) {
	if err := receipt.Validate(); err != nil {
		return false, err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, deleted := store.accountDeletions[receipt.PersonID]; deleted {
		receipt.BuyerEmail = ""
	}
	if existing := store.receipts[receipt.SourceReference]; existing != nil {
		if !sameReceipt(existing, receipt) {
			return false, ErrOpenAccessConflict
		}
		*receipt = *existing
		return false, nil
	}
	copy := *receipt
	copy.ID = randomID()
	copy.ReceiptNumber = receiptNumber(copy.OrderPublicID)
	copy.CreatedAt = time.Now().UTC()
	store.receipts[copy.SourceReference] = &copy
	*receipt = copy
	return true, nil
}

func (store *MemoryStore) SaveReceiptAdjustment(_ context.Context, adjustment *ReceiptAdjustment) (bool, error) {
	if err := adjustment.Validate(); err != nil {
		return false, err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	receipt := store.receipts[adjustment.ReceiptSourceReference]
	if receipt == nil || receipt.PersonID != adjustment.PersonID {
		return false, ErrNotFound
	}
	if existing := store.receiptAdjustments[adjustment.SourceReference]; existing != nil {
		if !sameReceiptAdjustment(existing, adjustment) {
			return false, ErrOpenAccessConflict
		}
		*adjustment = *existing
		return false, nil
	}
	refunded, refundedSats := int64(0), int64(0)
	for _, existing := range store.receiptAdjustments {
		if existing.ReceiptID == receipt.ID {
			refunded += existing.AmountCents
			refundedSats += existing.AmountSatoshis
		}
	}
	if refunded+adjustment.AmountCents > receipt.AmountCents {
		return false, errors.New("receipt adjustments exceed the original payment")
	}
	if adjustment.AmountSatoshis > 0 && (receipt.Provider != "opennode" || (adjustment.AmountCents == 0 && receipt.SettledSats <= 0) || (receipt.SettledSats > 0 && adjustment.AmountSatoshis > receipt.SettledSats-refundedSats)) {
		return false, errors.New("Bitcoin receipt adjustments exceed the original payment")
	}
	copy := *adjustment
	copy.ID = randomUUID()
	copy.ReceiptID = receipt.ID
	copy.AdjustmentNumber = receiptAdjustmentNumber(receipt.ReceiptNumber, copy.SourceReference)
	copy.CreatedAt = time.Now().UTC()
	store.receiptAdjustments[copy.SourceReference] = &copy
	*adjustment = copy
	return true, nil
}

func (store *MemoryStore) ReceiptsByPerson(_ context.Context, personID string) ([]Receipt, error) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	result := make([]Receipt, 0)
	for _, receipt := range store.receipts {
		if receipt.PersonID == personID {
			copy := *receipt
			for _, adjustment := range store.receiptAdjustments {
				if adjustment.ReceiptID == receipt.ID {
					copy.Adjustments = append(copy.Adjustments, *adjustment)
				}
			}
			sort.Slice(copy.Adjustments, func(i, j int) bool { return copy.Adjustments[i].AdjustedAt.Before(copy.Adjustments[j].AdjustedAt) })
			result = append(result, copy)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].PaidAt.After(result[j].PaidAt) })
	return result, nil
}

func (store *MemoryStore) ReceiptByIDForPerson(_ context.Context, personID, receiptID string) (*Receipt, error) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	for _, receipt := range store.receipts {
		if receipt.ID == receiptID && receipt.PersonID == personID {
			copy := *receipt
			for _, adjustment := range store.receiptAdjustments {
				if adjustment.ReceiptID == receipt.ID {
					copy.Adjustments = append(copy.Adjustments, *adjustment)
				}
			}
			sort.Slice(copy.Adjustments, func(i, j int) bool { return copy.Adjustments[i].AdjustedAt.Before(copy.Adjustments[j].AdjustedAt) })
			return &copy, nil
		}
	}
	return nil, ErrNotFound
}

func (store *PostgresStore) SaveReceipt(ctx context.Context, receipt *Receipt) (bool, error) {
	if err := receipt.Validate(); err != nil {
		return false, err
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-account:'||$1,0))`, receipt.PersonID); err != nil {
		return false, err
	}
	var deleted bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$1)`, receipt.PersonID).Scan(&deleted); err != nil {
		return false, err
	}
	if deleted {
		receipt.BuyerEmail = ""
	}
	receipt.ReceiptNumber = receiptNumber(receipt.OrderPublicID)
	command, err := tx.Exec(ctx, `INSERT INTO insider_receipts(
		receipt_number,source_reference,order_public_id,person_id,buyer_email,product_code,resource_id,
		description,provider,provider_reference,merchant_name,amount_cents,tax_cents,settled_sats,currency,quoted_at,paid_at,access_ends_at
	) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18) ON CONFLICT(source_reference) DO NOTHING`,
		receipt.ReceiptNumber, receipt.SourceReference, receipt.OrderPublicID, receipt.PersonID, strings.ToLower(receipt.BuyerEmail),
		receipt.ProductCode, receipt.ResourceID, receipt.Description, receipt.Provider, receipt.ProviderReference,
		receipt.MerchantName, receipt.AmountCents, receipt.TaxCents, receipt.SettledSats, receipt.Currency, receipt.QuotedAt, receipt.PaidAt, receipt.AccessEndsAt)
	if err != nil {
		return false, err
	}
	created := command.RowsAffected() == 1
	loaded, err := scanReceipt(tx.QueryRow(ctx, receiptSelect+` WHERE source_reference=$1`, receipt.SourceReference))
	if err != nil {
		return false, err
	}
	if !sameReceipt(loaded, receipt) {
		return false, ErrOpenAccessConflict
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	*receipt = *loaded
	return created, nil
}

func (store *PostgresStore) SaveReceiptAdjustment(ctx context.Context, adjustment *ReceiptAdjustment) (bool, error) {
	if err := adjustment.Validate(); err != nil {
		return false, err
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var receiptID, receiptNumber, provider string
	var receiptAmount, settledSats int64
	err = tx.QueryRow(ctx, `SELECT id::text,receipt_number,amount_cents,provider,settled_sats FROM insider_receipts
		WHERE source_reference=$1 AND person_id=$2 FOR UPDATE`, adjustment.ReceiptSourceReference, adjustment.PersonID).Scan(&receiptID, &receiptNumber, &receiptAmount, &provider, &settledSats)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	adjustment.AdjustmentNumber = receiptAdjustmentNumber(receiptNumber, adjustment.SourceReference)
	loaded, existingErr := scanReceiptAdjustment(tx.QueryRow(ctx, receiptAdjustmentSelect+` WHERE adjustment.source_reference=$1`, adjustment.SourceReference))
	if existingErr == nil {
		if !sameReceiptAdjustment(loaded, adjustment) {
			return false, ErrOpenAccessConflict
		}
		*adjustment = *loaded
		return false, tx.Commit(ctx)
	}
	if !errors.Is(existingErr, pgx.ErrNoRows) {
		return false, existingErr
	}
	var refunded, refundedSats int64
	if err := tx.QueryRow(ctx, `SELECT coalesce(sum(amount_cents),0),coalesce(sum(amount_satoshis),0) FROM insider_receipt_adjustments WHERE receipt_id=$1::uuid`, receiptID).Scan(&refunded, &refundedSats); err != nil {
		return false, err
	}
	if refunded+adjustment.AmountCents > receiptAmount {
		return false, errors.New("receipt adjustments exceed the original payment")
	}
	if adjustment.AmountSatoshis > 0 && (provider != "opennode" || (adjustment.AmountCents == 0 && settledSats <= 0) || (settledSats > 0 && adjustment.AmountSatoshis > settledSats-refundedSats)) {
		return false, errors.New("Bitcoin receipt adjustments exceed the original payment")
	}
	err = tx.QueryRow(ctx, `INSERT INTO insider_receipt_adjustments(
		adjustment_number,source_reference,receipt_id,provider_reference,amount_cents,currency,reason,adjusted_at,amount_satoshis
	) VALUES($1,$2,$3::uuid,$4,$5,$6,$7,$8,$9) RETURNING id::text,created_at`,
		adjustment.AdjustmentNumber, adjustment.SourceReference, receiptID, adjustment.ProviderReference,
		adjustment.AmountCents, adjustment.Currency, adjustment.Reason, adjustment.AdjustedAt, adjustment.AmountSatoshis).Scan(&adjustment.ID, &adjustment.CreatedAt)
	if err != nil {
		return false, err
	}
	adjustment.ReceiptID = receiptID
	return true, tx.Commit(ctx)
}

func (store *PostgresStore) ReceiptsByPerson(ctx context.Context, personID string) ([]Receipt, error) {
	rows, err := store.pool.Query(ctx, receiptSelect+` WHERE person_id=$1 ORDER BY paid_at DESC,id DESC`, strings.TrimSpace(personID))
	if err != nil {
		return nil, err
	}
	result := make([]Receipt, 0)
	for rows.Next() {
		receipt, err := scanReceipt(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *receipt)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for index := range result {
		adjustments, err := store.receiptAdjustments(ctx, result[index].ID)
		if err != nil {
			return nil, err
		}
		result[index].Adjustments = adjustments
	}
	return result, nil
}

func (store *PostgresStore) ReceiptByIDForPerson(ctx context.Context, personID, receiptID string) (*Receipt, error) {
	receipt, err := scanReceipt(store.pool.QueryRow(ctx, receiptSelect+` WHERE id::text=$1 AND person_id=$2`, strings.TrimSpace(receiptID), strings.TrimSpace(personID)))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err == nil {
		receipt.Adjustments, err = store.receiptAdjustments(ctx, receipt.ID)
	}
	return receipt, err
}

func (store *PostgresStore) receiptBySource(ctx context.Context, source string) (*Receipt, error) {
	receipt, err := scanReceipt(store.pool.QueryRow(ctx, receiptSelect+` WHERE source_reference=$1`, source))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return receipt, err
}

const receiptSelect = `SELECT id::text,receipt_number,source_reference,order_public_id,person_id,buyer_email::text,
	product_code,resource_id,description,provider,provider_reference,merchant_name,amount_cents,tax_cents,settled_sats,
	currency,quoted_at,paid_at,access_ends_at,created_at FROM insider_receipts`

func scanReceipt(row rowScanner) (*Receipt, error) {
	receipt := new(Receipt)
	err := row.Scan(&receipt.ID, &receipt.ReceiptNumber, &receipt.SourceReference, &receipt.OrderPublicID,
		&receipt.PersonID, &receipt.BuyerEmail, &receipt.ProductCode, &receipt.ResourceID, &receipt.Description,
		&receipt.Provider, &receipt.ProviderReference, &receipt.MerchantName, &receipt.AmountCents, &receipt.TaxCents,
		&receipt.SettledSats, &receipt.Currency, &receipt.QuotedAt, &receipt.PaidAt, &receipt.AccessEndsAt, &receipt.CreatedAt)
	return receipt, err
}

const receiptAdjustmentSelect = `SELECT adjustment.id::text,adjustment.adjustment_number,adjustment.source_reference,
	receipt.source_reference,adjustment.receipt_id::text,receipt.person_id,adjustment.provider_reference,
	adjustment.amount_cents,adjustment.currency,adjustment.reason,adjustment.adjusted_at,adjustment.created_at,adjustment.amount_satoshis
	FROM insider_receipt_adjustments adjustment JOIN insider_receipts receipt ON receipt.id=adjustment.receipt_id`

func scanReceiptAdjustment(row rowScanner) (*ReceiptAdjustment, error) {
	adjustment := new(ReceiptAdjustment)
	err := row.Scan(&adjustment.ID, &adjustment.AdjustmentNumber, &adjustment.SourceReference,
		&adjustment.ReceiptSourceReference, &adjustment.ReceiptID, &adjustment.PersonID,
		&adjustment.ProviderReference, &adjustment.AmountCents, &adjustment.Currency,
		&adjustment.Reason, &adjustment.AdjustedAt, &adjustment.CreatedAt, &adjustment.AmountSatoshis)
	return adjustment, err
}

func (store *PostgresStore) receiptAdjustmentBySource(ctx context.Context, source string) (*ReceiptAdjustment, error) {
	adjustment, err := scanReceiptAdjustment(store.pool.QueryRow(ctx, receiptAdjustmentSelect+` WHERE adjustment.source_reference=$1`, source))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return adjustment, err
}

func (store *PostgresStore) receiptAdjustments(ctx context.Context, receiptID string) ([]ReceiptAdjustment, error) {
	rows, err := store.pool.Query(ctx, receiptAdjustmentSelect+` WHERE adjustment.receipt_id=$1::uuid ORDER BY adjustment.adjusted_at,adjustment.id`, receiptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var adjustments []ReceiptAdjustment
	for rows.Next() {
		adjustment, err := scanReceiptAdjustment(rows)
		if err != nil {
			return nil, err
		}
		adjustments = append(adjustments, *adjustment)
	}
	return adjustments, rows.Err()
}

func receiptNumber(orderPublicID string) string {
	compact := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(orderPublicID), "-", ""))
	return "INS-" + compact
}

func receiptAdjustmentNumber(receiptNumber, sourceReference string) string {
	digest := sha256.Sum256([]byte(sourceReference))
	return receiptNumber + "-A" + strings.ToUpper(hex.EncodeToString(digest[:4]))
}

func sameReceipt(left, right *Receipt) bool {
	return left != nil && right != nil && left.SourceReference == right.SourceReference && left.OrderPublicID == right.OrderPublicID &&
		left.PersonID == right.PersonID && strings.EqualFold(left.BuyerEmail, right.BuyerEmail) && left.ProductCode == right.ProductCode &&
		left.ResourceID == right.ResourceID && left.Description == right.Description && left.Provider == right.Provider &&
		left.ProviderReference == right.ProviderReference && left.MerchantName == right.MerchantName && left.AmountCents == right.AmountCents &&
		left.TaxCents == right.TaxCents && left.SettledSats == right.SettledSats && left.Currency == right.Currency &&
		left.QuotedAt.Equal(right.QuotedAt) && left.PaidAt.Equal(right.PaidAt) && sameOptionalTime(left.AccessEndsAt, right.AccessEndsAt)
}

func sameReceiptAdjustment(left, right *ReceiptAdjustment) bool {
	return left != nil && right != nil && left.SourceReference == right.SourceReference &&
		left.ReceiptSourceReference == right.ReceiptSourceReference && left.PersonID == right.PersonID &&
		left.ProviderReference == right.ProviderReference && left.AmountCents == right.AmountCents &&
		left.Currency == right.Currency && left.AmountSatoshis == right.AmountSatoshis && left.Reason == right.Reason && left.AdjustedAt.Equal(right.AdjustedAt)
}

func receiptText(receipt *Receipt) string {
	provider := strings.ToUpper(receipt.Provider[:1]) + receipt.Provider[1:]
	lightning := ""
	if receipt.SettledSats > 0 {
		lightning = fmt.Sprintf("\nBitcoin settled: %d sats\nUSD quote time: %s", receipt.SettledSats, receipt.QuotedAt.Format(time.RFC1123))
	}
	return fmt.Sprintf("Bitcoin++ Insider Edition\n\nReceipt %s\nMerchant: %s\n%s\nSubtotal: %s\nTax: %s\nTotal: %s\nPaid with: %s\nPaid: %s%s\n\nThis payment changes reading access only. It does not subscribe you to email.",
		receipt.ReceiptNumber, receipt.MerchantName, receipt.Description, FormatUSD(receipt.AmountCents-receipt.TaxCents), FormatUSD(receipt.TaxCents),
		FormatUSD(receipt.AmountCents), provider, receipt.PaidAt.Format(time.RFC1123), lightning)
}

func (server *Server) saveAndSendReceipt(request *http.Request, payload openAccessFulfillmentPayload) error {
	receipt := &Receipt{
		SourceReference: payload.SourceReference, OrderPublicID: payload.OrderPublicID,
		PersonID: payload.PersonID, BuyerEmail: payload.BuyerEmail, ProductCode: payload.ProductCode,
		ResourceID: payload.ResourceID, Description: payload.Description, Provider: payload.Provider,
		ProviderReference: payload.ProviderReference, MerchantName: payload.MerchantName,
		AmountCents: payload.AmountCents, TaxCents: payload.TaxCents, SettledSats: payload.SettledSats,
		Currency: strings.ToUpper(strings.TrimSpace(payload.Currency)), QuotedAt: payload.QuotedAt.UTC(),
		PaidAt: payload.OccurredAt.UTC(),
	}
	if !payload.AccessEndsAt.IsZero() {
		endsAt := payload.AccessEndsAt.UTC()
		receipt.AccessEndsAt = &endsAt
	}
	if _, err := server.store.SaveReceipt(request.Context(), receipt); err != nil {
		return err
	}
	provider := strings.ToUpper(receipt.Provider[:1]) + receipt.Provider[1:]
	htmlBody := fmt.Sprintf(`<!doctype html><html><body style="margin:0;background:#080808;color:#f4f1e8;font-family:Arial,sans-serif"><main style="max-width:620px;margin:auto;padding:38px"><p style="color:#a7d129;font-size:12px;font-weight:700;letter-spacing:.12em">BITCOIN++ INSIDER EDITION</p><h1 style="font-size:32px">Payment receipt</h1><section style="border:1px solid #a7d129;padding:24px"><p><b>Receipt</b><br>%s</p><p><b>Merchant</b><br>%s</p><p><b>%s</b></p><p style="font-size:28px">%s</p><p>Tax: %s · Paid with %s on %s.</p></section><p style="color:#aaa;line-height:1.5">This payment changes reading access only. It does not subscribe you to email.</p></main></body></html>`,
		html.EscapeString(receipt.ReceiptNumber), html.EscapeString(receipt.MerchantName), html.EscapeString(receipt.Description), html.EscapeString(FormatUSD(receipt.AmountCents)),
		html.EscapeString(FormatUSD(receipt.TaxCents)), html.EscapeString(provider), html.EscapeString(receipt.PaidAt.Format("January 2, 2006")))
	email := transactionalEmailRequest{
		PersonID: receipt.PersonID, SchemaVersion: 1, Kind: "insider.receipt", IdempotencyKey: "insider-receipt:" + receipt.SourceReference,
		Subject: "Your Bitcoin++ Insider receipt · " + receipt.ReceiptNumber,
		Text:    receiptText(receipt), HTML: htmlBody,
	}
	email.Recipient.Email = receipt.BuyerEmail
	return server.enqueueReceiptEmail(request.Context(), email)
}

func (server *Server) saveAndSendReceiptAdjustment(request *http.Request, payload openAccessFulfillmentPayload) error {
	adjustment := &ReceiptAdjustment{
		SourceReference:        payload.Provider + ":" + payload.AdjustmentReference,
		ReceiptSourceReference: payload.SourceReference, PersonID: payload.PersonID,
		ProviderReference: payload.AdjustmentReference, AmountCents: payload.AdjustmentAmountCents,
		AmountSatoshis: payload.AdjustmentAmountSatoshis,
		Currency:       strings.ToUpper(strings.TrimSpace(payload.Currency)), Reason: payload.AdjustmentReason,
		AdjustedAt: payload.OccurredAt.UTC(),
	}
	if _, err := server.store.SaveReceiptAdjustment(request.Context(), adjustment); err != nil {
		return err
	}
	receipt, err := server.store.ReceiptByIDForPerson(request.Context(), adjustment.PersonID, adjustment.ReceiptID)
	if err != nil {
		return err
	}
	reason := strings.TrimSpace(adjustment.Reason)
	if reason == "" {
		reason = "Refund"
	}
	bitcoinText, bitcoinHTML := "", ""
	if adjustment.AmountSatoshis > 0 {
		bitcoinText = fmt.Sprintf("\nBitcoin refunded: %d sats", adjustment.AmountSatoshis)
		bitcoinHTML = fmt.Sprintf("<p><b>Bitcoin refunded</b><br>%d sats</p>", adjustment.AmountSatoshis)
	}
	textBody := fmt.Sprintf("Bitcoin++ Insider Edition\n\nReceipt adjustment %s\nOriginal receipt: %s\nMerchant: %s\nRefund: %s\nReason: %s\nAdjusted: %s\nRemaining paid total: %s\n\nThis is linked to the original payment receipt; it does not replace or rewrite it.",
		adjustment.AdjustmentNumber, receipt.ReceiptNumber, receipt.MerchantName, FormatUSD(adjustment.AmountCents), reason,
		adjustment.AdjustedAt.Format(time.RFC1123), FormatUSD(receipt.NetPaidCents())) + bitcoinText
	htmlBody := fmt.Sprintf(`<!doctype html><html><body style="margin:0;background:#080808;color:#f4f1e8;font-family:Arial,sans-serif"><main style="max-width:620px;margin:auto;padding:38px"><p style="color:#a7d129;font-size:12px;font-weight:700;letter-spacing:.12em">BITCOIN++ INSIDER EDITION</p><h1 style="font-size:32px">Receipt adjustment</h1><section style="border:1px solid #a7d129;padding:24px"><p><b>Adjustment</b><br>%s</p><p><b>Original receipt</b><br>%s</p><p><b>Merchant</b><br>%s</p><p style="font-size:28px">−%s</p>%s<p>%s · %s</p><p><b>Remaining paid total</b><br>%s</p></section><p style="color:#aaa;line-height:1.5">This adjustment is linked to the original receipt; the payment record itself was not rewritten.</p></main></body></html>`,
		html.EscapeString(adjustment.AdjustmentNumber), html.EscapeString(receipt.ReceiptNumber), html.EscapeString(receipt.MerchantName),
		html.EscapeString(FormatUSD(adjustment.AmountCents)), bitcoinHTML, html.EscapeString(reason), html.EscapeString(adjustment.AdjustedAt.Format("January 2, 2006")),
		html.EscapeString(FormatUSD(receipt.NetPaidCents())))
	email := transactionalEmailRequest{
		PersonID: receipt.PersonID, SchemaVersion: 1, Kind: "insider.receipt_adjustment", IdempotencyKey: "insider-receipt-adjustment:" + adjustment.SourceReference,
		Subject: "Bitcoin++ Insider receipt adjustment · " + adjustment.AdjustmentNumber,
		Text:    textBody, HTML: htmlBody,
	}
	email.Recipient.Email = receipt.BuyerEmail
	return server.enqueueReceiptEmail(request.Context(), email)
}

func sameOptionalTime(left, right *time.Time) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.Equal(*right)
}

// Late settlements/refunds still reconcile their financial facts after deletion,
// but must not send mail or make the central service retry a completed projection.
func (server *Server) enqueueReceiptEmail(ctx context.Context, email transactionalEmailRequest) error {
	deleted, err := server.store.AccountDeleted(ctx, email.PersonID)
	if err != nil {
		return err
	}
	if deleted {
		return nil
	}
	err = server.enqueueTransactionalEmail(ctx, email)
	if errors.Is(err, ErrAccountDeleted) {
		return nil
	}
	return err
}
