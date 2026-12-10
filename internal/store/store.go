// Package store is the Postgres persistence layer. Business rules live in
// package swag; the store only guarantees atomicity (e.g. a request's limit
// check and insert happen under one per-user lock).
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hackclub/merch/internal/auth"
	"github.com/hackclub/merch/internal/swag"
	"github.com/hackclub/merch/internal/theseus"
)

var (
	ErrNotFound      = errors.New("not found")
	ErrConflict      = errors.New("already exists")
	ErrBadTransition = errors.New("request is not in a state that allows this")
	ErrAlreadyMailed = errors.New("the warehouse already mailed this request")
)

type Store struct{ pool *pgxpool.Pool }

func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// ---- users & sessions ----

type User struct {
	ID                 int64         `json:"id"`
	HCAID              string        `json:"-"`
	Email              string        `json:"email"`
	Name               string        `json:"name"`
	SlackID            string        `json:"slack_id"`
	VerificationStatus string        `json:"verification_status"`
	Address            *swag.Address `json:"address,omitempty"` // from Hack Club Auth, for prefilling
}

const userCols = `id, coalesce(hca_id, ''), email, name, slack_id, verification_status, address`

func scanUser(row pgx.Row) (*User, error) {
	var u User
	err := row.Scan(&u.ID, &u.HCAID, &u.Email, &u.Name, &u.SlackID, &u.VerificationStatus, &u.Address)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &u, err
}

// UpsertUser records a Hack Club Auth sign-in. A returning user is matched by
// HCA id; a first sign-in claims any imported placeholder with the same email
// (so historical requests count toward their limits); otherwise a user is created.
func (s *Store) UpsertUser(ctx context.Context, id auth.Identity) (*User, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	args := []any{id.ID, id.Email, id.Name, id.SlackID, id.VerificationStatus, id.Address}
	u, err := scanUser(tx.QueryRow(ctx, `
		UPDATE users SET email = $2, name = $3, slack_id = $4, verification_status = $5,
			address = coalesce($6, address), last_login_at = now()
		WHERE hca_id = $1 RETURNING `+userCols, args...))
	if errors.Is(err, ErrNotFound) {
		u, err = scanUser(tx.QueryRow(ctx, `
			UPDATE users SET hca_id = $1, email = $2, name = $3, slack_id = $4, verification_status = $5,
				address = coalesce($6, address), last_login_at = now()
			WHERE id = (SELECT id FROM users WHERE hca_id IS NULL AND lower(email) = lower($2) LIMIT 1)
			RETURNING `+userCols, args...))
	}
	if errors.Is(err, ErrNotFound) {
		u, err = scanUser(tx.QueryRow(ctx, `
			INSERT INTO users (hca_id, email, name, slack_id, verification_status, address)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+userCols, args...))
	}
	if err != nil {
		return nil, err
	}
	return u, tx.Commit(ctx)
}

func hashToken(tok string) []byte {
	h := sha256.Sum256([]byte(tok))
	return h[:]
}

// CreateSession returns an opaque bearer token; only its hash is stored.
func (s *Store) CreateSession(ctx context.Context, userID int64, ttl time.Duration) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	_, err := s.pool.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`,
		hashToken(tok), userID, time.Now().Add(ttl))
	return tok, err
}

func (s *Store) UserBySession(ctx context.Context, tok string) (*User, error) {
	return scanUser(s.pool.QueryRow(ctx, `
		SELECT u.id, coalesce(u.hca_id, ''), u.email, u.name, u.slack_id, u.verification_status, u.address
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.expires_at > now()`, hashToken(tok)))
}

func (s *Store) DeleteSession(ctx context.Context, tok string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, hashToken(tok))
	return err
}

// ---- settings ----

func (s *Store) GetSettings(ctx context.Context) (swag.Settings, error) {
	var st swag.Settings
	err := s.pool.QueryRow(ctx, `SELECT requests_open, international_shipping_fee_cents FROM settings`).
		Scan(&st.RequestsOpen, &st.InternationalShippingFeeCents)
	return st, err
}

func (s *Store) UpdateSettings(ctx context.Context, st swag.Settings) error {
	_, err := s.pool.Exec(ctx, `UPDATE settings SET requests_open = $1, international_shipping_fee_cents = $2, updated_at = now()`,
		st.RequestsOpen, st.InternationalShippingFeeCents)
	return err
}

// ---- items ----

const itemCols = `id, sku, name, description, images, visible, sort_order, max_per_request, max_per_user, width_in, height_in, variants,
	finish, thickness_in, photos, packs, binding, pages, ships_with, club_only, clip, min_per_request, quick_picks, weight_oz, print_files, allow_backorder, staff_only, model, use_up_first, staff_max_per_request`

func scanItem(row pgx.Row) (swag.Item, error) {
	var it swag.Item
	err := row.Scan(&it.ID, &it.SKU, &it.Name, &it.Description, &it.Images, &it.Visible, &it.SortOrder, &it.MaxPerRequest, &it.MaxPerUser, &it.WidthIn, &it.HeightIn, &it.Variants,
		&it.Finish, &it.ThicknessIn, &it.Photos, &it.Packs, &it.Binding, &it.Pages, &it.ShipsWith, &it.ClubOnly, &it.Clip, &it.MinPerRequest, &it.QuickPicks, &it.WeightOz, &it.PrintFiles, &it.AllowBackorder, &it.StaffOnly, &it.Model, &it.UseUpFirst, &it.StaffMaxPerRequest)
	if errors.Is(err, pgx.ErrNoRows) {
		return it, ErrNotFound
	}
	if it.Images == nil {
		it.Images = []string{}
	}
	if it.Variants == nil {
		it.Variants = []swag.Variant{}
	}
	if it.Photos == nil {
		it.Photos = []swag.Photo{}
	}
	if it.PrintFiles == nil {
		it.PrintFiles = []swag.PrintFile{}
	}
	if it.Pages == nil {
		it.Pages = []string{}
	}
	if it.ShipsWith == nil {
		it.ShipsWith = []string{}
	}
	if it.QuickPicks == nil {
		it.QuickPicks = []int{}
	}
	return it, mapErr(err)
}

func (s *Store) ListItems(ctx context.Context, visibleOnly bool) ([]swag.Item, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+itemCols+` FROM items WHERE visible OR NOT $1 ORDER BY sort_order, name`, visibleOnly)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Rows) (swag.Item, error) { return scanItem(r) })
}

func (s *Store) GetItem(ctx context.Context, id int64) (swag.Item, error) {
	return scanItem(s.pool.QueryRow(ctx, `SELECT `+itemCols+` FROM items WHERE id = $1`, id))
}

func (s *Store) CreateItem(ctx context.Context, it swag.Item) (swag.Item, error) {
	return s.saveItem(ctx, it, false, `
		INSERT INTO items (sku, name, description, images, visible, sort_order, max_per_request, max_per_user, width_in, height_in, variants,
			finish, thickness_in, photos, packs, binding, pages, ships_with, club_only, clip, min_per_request, quick_picks, weight_oz, print_files, allow_backorder, staff_only, model, use_up_first, staff_max_per_request)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29) RETURNING `+itemCols)
}

func (s *Store) UpdateItem(ctx context.Context, it swag.Item) (swag.Item, error) {
	return s.saveItem(ctx, it, true, `
		UPDATE items SET sku = $1, name = $2, description = $3, images = $4, visible = $5,
			sort_order = $6, max_per_request = $7, max_per_user = $8, width_in = $9, height_in = $10, variants = $11,
			finish = $12, thickness_in = $13, photos = $14, packs = $15, binding = $16, pages = $17, ships_with = $18, club_only = $19, clip = $20, min_per_request = $21, quick_picks = $22, weight_oz = $23, print_files = $24, allow_backorder = $25, staff_only = $26, model = $27, use_up_first = $28, staff_max_per_request = $29, updated_at = now()
		WHERE id = $30 RETURNING `+itemCols)
}

// saveItem writes an item and keeps every warehouse SKU on one item: a SKU
// already sold as another item's size is a conflict, and an item listed under
// one of this item's size SKUs (e.g. imported per-size shirts) is folded into
// this item, request history included.
func (s *Store) saveItem(ctx context.Context, it swag.Item, update bool, q string) (swag.Item, error) {
	if it.Variants == nil {
		it.Variants = []swag.Variant{}
	}
	skus := []string{it.SKU}
	for _, v := range it.Variants {
		skus = append(skus, v.SKU)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return it, err
	}
	defer tx.Rollback(ctx)
	var taken string
	err = tx.QueryRow(ctx, `
		SELECT v->>'sku' FROM items o, jsonb_array_elements(o.variants) v
		WHERE o.id <> $1 AND v->>'sku' = ANY($2) LIMIT 1`, it.ID, skus).Scan(&taken)
	if err == nil {
		return it, fmt.Errorf("%w: %s is a size of another item", ErrConflict, taken)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return it, err
	}
	if err := validateUseUpFirst(ctx, tx, it, update); err != nil {
		return it, err
	}
	args := []any{it.SKU, it.Name, it.Description, nonNil(it.Images), it.Visible, it.SortOrder, it.MaxPerRequest, it.MaxPerUser, it.WidthIn, it.HeightIn, it.Variants,
		it.Finish, it.ThicknessIn, photos(it.Photos), it.Packs, it.Binding, nonNil(it.Pages), nonNil(it.ShipsWith), it.ClubOnly, it.Clip, max(it.MinPerRequest, 1), nonNilInts(it.QuickPicks), it.WeightOz, printFiles(it.PrintFiles), it.AllowBackorder, it.StaffOnly, it.Model, it.UseUpFirst, it.StaffMaxPerRequest}
	if update {
		args = append(args, it.ID)
	}
	saved, err := scanItem(tx.QueryRow(ctx, q, args...))
	if err != nil {
		return saved, err
	}
	for _, v := range saved.Variants {
		if _, err := tx.Exec(ctx, `
			UPDATE swag_request_items SET item_id = $1, variant = $3
			WHERE sku = $2 AND item_id IN (SELECT id FROM items WHERE id = $1 OR sku = $2)`, saved.ID, v.SKU, v.Label); err != nil {
			return saved, mapErr(err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM items WHERE sku = $2 AND id <> $1`, saved.ID, v.SKU); err != nil {
			return saved, mapErr(err)
		}
	}
	return saved, tx.Commit(ctx)
}

// validateUseUpFirst ensures use_up_first links are acyclic and only chain
// items that are both sized or both sizeless.
func validateUseUpFirst(ctx context.Context, tx pgx.Tx, it swag.Item, update bool) error {
	hasVariants := len(it.Variants) > 0
	if it.UseUpFirst != nil {
		predID := *it.UseUpFirst
		if update && predID == it.ID {
			return fmt.Errorf("%w: an item can't be used up before itself", ErrConflict)
		}
		var next *int64
		var predVariants int
		err := tx.QueryRow(ctx, `SELECT use_up_first, jsonb_array_length(variants) FROM items WHERE id = $1`, predID).Scan(&next, &predVariants)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: the item to use up first doesn't exist", ErrConflict)
		} else if err != nil {
			return err
		}
		if hasVariants != (predVariants > 0) {
			return fmt.Errorf("%w: sized and sizeless items can't be chained", ErrConflict)
		}
		seen := map[int64]bool{predID: true}
		for next != nil {
			cur := *next
			if update && cur == it.ID {
				return fmt.Errorf("%w: use_up_first cannot form a cycle", ErrConflict)
			}
			if seen[cur] {
				return fmt.Errorf("%w: use_up_first cannot form a cycle", ErrConflict)
			}
			seen[cur] = true
			next = nil
			err := tx.QueryRow(ctx, `SELECT use_up_first FROM items WHERE id = $1`, cur).Scan(&next)
			if errors.Is(err, pgx.ErrNoRows) {
				break
			} else if err != nil {
				return err
			}
		}
	}
	if update {
		var childID int64
		err := tx.QueryRow(ctx, `
			SELECT id FROM items
			WHERE use_up_first = $1 AND (jsonb_array_length(variants) > 0) <> $2
			LIMIT 1`, it.ID, hasVariants).Scan(&childID)
		if err == nil {
			return fmt.Errorf("%w: sized and sizeless items can't be chained", ErrConflict)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	return nil
}

// AddItemPhoto appends a real-world photo to an item.
func (s *Store) AddItemPhoto(ctx context.Context, id int64, p swag.Photo) (swag.Item, error) {
	return scanItem(s.pool.QueryRow(ctx, `
		UPDATE items SET photos = photos || jsonb_build_array($2::jsonb), updated_at = now()
		WHERE id = $1 RETURNING `+itemCols, id, p))
}

func photos(ps []swag.Photo) []swag.Photo {
	if ps == nil {
		return []swag.Photo{}
	}
	return ps
}

// AddItemPrintFile appends a source print file to an item.
func (s *Store) AddItemPrintFile(ctx context.Context, id int64, f swag.PrintFile) (swag.Item, error) {
	return scanItem(s.pool.QueryRow(ctx, `
		UPDATE items SET print_files = print_files || jsonb_build_array($2::jsonb), updated_at = now()
		WHERE id = $1 RETURNING `+itemCols, id, f))
}

func printFiles(fs []swag.PrintFile) []swag.PrintFile {
	if fs == nil {
		return []swag.PrintFile{}
	}
	return fs
}

// AddItemImage appends an image URL to the end of an item's gallery.
func (s *Store) AddItemImage(ctx context.Context, id int64, url string) (swag.Item, error) {
	return scanItem(s.pool.QueryRow(ctx, `
		UPDATE items SET images = array_append(images, $2), updated_at = now()
		WHERE id = $1 RETURNING `+itemCols, id, url))
}

// AddItemPage appends a page image to the end of a booklet's pages.
func (s *Store) AddItemPage(ctx context.Context, id int64, url string) (swag.Item, error) {
	return scanItem(s.pool.QueryRow(ctx, `
		UPDATE items SET pages = array_append(pages, $2), updated_at = now()
		WHERE id = $1 RETURNING `+itemCols, id, url))
}

// ItemsBySKU returns the items listed under the given SKUs, hidden ones included.
func (s *Store) ItemsBySKU(ctx context.Context, skus []string) ([]swag.Item, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+itemCols+` FROM items WHERE sku = ANY($1) ORDER BY sort_order, name`, skus)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Rows) (swag.Item, error) { return scanItem(r) })
}

// ItemForSKU finds the item a warehouse SKU belongs to: its own SKU or one of
// its sizes' (a SKU belongs to one item).
func (s *Store) ItemForSKU(ctx context.Context, sku string) (swag.Item, error) {
	it, err := scanItem(s.pool.QueryRow(ctx, `SELECT `+itemCols+` FROM items
		WHERE sku = $1 OR EXISTS (SELECT 1 FROM jsonb_array_elements(variants) v WHERE v->>'sku' = $1)
		ORDER BY id LIMIT 1`, sku))
	if errors.Is(err, pgx.ErrNoRows) {
		return it, ErrNotFound
	}
	return it, err
}

// nonNil keeps NOT NULL array columns from receiving SQL NULL.
func nonNil(ss []string) []string {
	if ss == nil {
		return []string{}
	}
	return ss
}

// ---- swag requests ----

type RequestLine struct {
	ItemID   int64  `json:"item_id"`
	SKU      string `json:"sku"` // the warehouse SKU shipped (the size's SKU for sized items)
	Name     string `json:"name"`
	Variant  string `json:"variant,omitempty"` // size label, e.g. "M"
	Quantity int    `json:"quantity"`
	// What was asked for, when an admin shipped a different quantity (0 = added
	// by the admin, not asked for).
	RequestedQuantity *int `json:"requested_quantity,omitempty"`
}

type Request struct {
	ID               int64         `json:"id"`
	UserID           int64         `json:"user_id"`
	UserEmail        string        `json:"user_email,omitempty"`
	Status           swag.Status   `json:"status"`
	Purpose          swag.Purpose  `json:"purpose"`
	Address          swag.Address  `json:"address"`
	ShippingFeeCents int           `json:"shipping_fee_cents"`
	PaidAt           *time.Time    `json:"paid_at"`
	RefundedAt       *time.Time    `json:"refunded_at,omitempty"` // when shipping money went back
	RefundedCents    int           `json:"refunded_cents"`        // how much
	Note             string        `json:"note"`
	AdminNote        string        `json:"admin_note"`
	InternalNote     string        `json:"internal_note,omitempty"` // admin-only
	TheseusOrderID   string        `json:"theseus_order_id"`
	TrackingNumber   string        `json:"tracking_number"`
	Carrier          string        `json:"carrier"`
	MailedAt         *time.Time    `json:"mailed_at"`
	DispatchedAt     *time.Time    `json:"dispatched_at"`
	WarehouseCosts   theseus.Costs `json:"warehouse_costs"` // what mail.hackclub.com charged, as far as it's said
	Source           string        `json:"source"`
	AirtableRecordID string        `json:"airtable_record_id,omitempty"`
	CreatedAt        time.Time     `json:"created_at"`
	Lines            []RequestLine `json:"lines"`

	// Stripe: the request's card payment (paid once paid_at is set).
	StripePaymentIntent string `json:"stripe_payment_intent,omitempty"`
	PrintRunID          *int64 `json:"print_run_id,omitempty"`
}

type NewRequest struct {
	UserID           int64
	Address          swag.Address
	Purpose          swag.Purpose
	Lines            []swag.Line
	Status           swag.Status
	ShippingFeeCents int
	Note             string
}

// UsageCheck receives the user's prior per-item quantities (excluding
// rejected/cancelled requests) and may veto.
type UsageCheck func(prior map[int64]int) error

// RequestPrepare runs inside CreateRequestWithStock's transaction under a
// transaction-scoped advisory lock, receiving the user's prior per-item
// quantities and the currently held per-SKU quantities. It may mutate nr (e.g.
// resolved fallback lines, status, shipping fee) before insertion or return an
// error to abort.
type RequestPrepare func(nr *NewRequest, prior map[int64]int, held map[string]int) error

// createRequestLockKey serializes request creation transactions via
// pg_advisory_xact_lock so concurrent requests can't race on the last units of
// a fallback tier.
const createRequestLockKey int64 = 0x6d65726368726571

type rowQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func heldQuantities(ctx context.Context, q rowQuerier) (map[string]int, error) {
	rows, err := q.Query(ctx, `
		SELECT ri.sku, sum(ri.quantity)::int FROM swag_request_items ri
		JOIN swag_requests r ON r.id = ri.request_id
		WHERE r.status IN ('awaiting_payment', 'pending')
		GROUP BY ri.sku`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	held := map[string]int{}
	for rows.Next() {
		var sku string
		var n int
		if err := rows.Scan(&sku, &n); err != nil {
			return nil, err
		}
		held[sku] = n
	}
	return held, rows.Err()
}

// HeldQuantities is how many of each SKU open requests (awaiting payment or
// pending) will take from the warehouse once they ship. Dispatched requests
// aren't counted: the warehouse's in_stock (Zenventory's sellable) already
// deducts placed orders on creation, not when they're mailed.
func (s *Store) HeldQuantities(ctx context.Context) (map[string]int, error) {
	return heldQuantities(ctx, s.pool)
}

// CreateRequest locks the user row, computes usage, runs check, and inserts —
// all in one transaction so concurrent requests can't both slip under a limit.
func (s *Store) CreateRequest(ctx context.Context, nr NewRequest, check UsageCheck) (*Request, error) {
	return s.CreateRequestWithStock(ctx, nr, func(_ *NewRequest, prior map[int64]int, _ map[string]int) error {
		if check == nil {
			return nil
		}
		return check(prior)
	})
}

// CreateRequestWithStock takes a transaction-scoped advisory lock, locks the
// user row, reads the user's prior per-item quantities and all open held
// per-SKU quantities in the same transaction, runs prepare (which may resolve
// lines and set status/fee), and inserts the request.
func (s *Store) CreateRequestWithStock(ctx context.Context, nr NewRequest, prepare RequestPrepare) (*Request, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, createRequestLockKey); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, nr.UserID); err != nil {
		return nil, err
	}
	prior := map[int64]int{}
	rows, err := tx.Query(ctx, `
		SELECT ri.item_id, sum(ri.quantity)::int FROM swag_request_items ri
		JOIN swag_requests r ON r.id = ri.request_id
		WHERE r.user_id = $1 AND r.status NOT IN ('rejected', 'cancelled')
		GROUP BY ri.item_id`, nr.UserID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var q int
		if err := rows.Scan(&id, &q); err != nil {
			return nil, err
		}
		prior[id] = q
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	held, err := heldQuantities(ctx, tx)
	if err != nil {
		return nil, err
	}
	if prepare != nil {
		if err := prepare(&nr, prior, held); err != nil {
			return nil, err
		}
	}

	a := nr.Address
	var id int64
	err = tx.QueryRow(ctx, `
		INSERT INTO swag_requests (user_id, status, first_name, last_name, line_1, line_2, city, state, postal_code, country, phone_number, shipping_fee_cents, note, purpose)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14) RETURNING id`,
		nr.UserID, nr.Status, a.FirstName, a.LastName, a.Line1, a.Line2, a.City, a.State, a.PostalCode, a.Country, a.Phone, nr.ShippingFeeCents, nr.Note, nr.Purpose).Scan(&id)
	if err != nil {
		return nil, mapErr(err)
	}
	for _, l := range nr.Lines {
		tag, err := tx.Exec(ctx, `
			INSERT INTO swag_request_items (request_id, item_id, quantity, sku, variant)
			SELECT $1, i.id, $3, coalesce(nullif($4, ''), i.sku),
				coalesce((SELECT v->>'label' FROM jsonb_array_elements(i.variants) v WHERE v->>'sku' = $4 LIMIT 1), '')
			FROM items i WHERE i.id = $2`, id, l.ItemID, l.Quantity, l.SKU)
		if err != nil {
			return nil, mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return nil, fmt.Errorf("item %d: %w", l.ItemID, ErrNotFound)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetRequest(ctx, id)
}

const requestSelect = `
	SELECT r.id, r.user_id, u.email, r.status, r.purpose, r.first_name, r.last_name, r.line_1, r.line_2, r.city, r.state,
		r.postal_code, r.country, r.phone_number, r.shipping_fee_cents, r.paid_at, r.note, r.admin_note, r.internal_note,
		coalesce(r.theseus_order_id, ''), r.tracking_number, r.carrier, r.mailed_at, r.source, r.airtable_record_id,
		r.stripe_payment_intent, r.refunded_at, r.refunded_cents, r.created_at,
		r.dispatched_at, r.warehouse_contents_cents, r.warehouse_labor_cents, r.warehouse_postage_cents,
		(SELECT id FROM print_runs p WHERE p.shipment_request_id=r.id)
	FROM swag_requests r JOIN users u ON u.id = r.user_id`

func scanRequest(row pgx.Row) (*Request, error) {
	var r Request
	a := &r.Address
	err := row.Scan(&r.ID, &r.UserID, &r.UserEmail, &r.Status, &r.Purpose, &a.FirstName, &a.LastName, &a.Line1, &a.Line2, &a.City, &a.State,
		&a.PostalCode, &a.Country, &a.Phone, &r.ShippingFeeCents, &r.PaidAt, &r.Note, &r.AdminNote, &r.InternalNote,
		&r.TheseusOrderID, &r.TrackingNumber, &r.Carrier, &r.MailedAt, &r.Source, &r.AirtableRecordID,
		&r.StripePaymentIntent, &r.RefundedAt, &r.RefundedCents, &r.CreatedAt,
		&r.DispatchedAt, &r.WarehouseCosts.ContentsCents, &r.WarehouseCosts.LaborCents, &r.WarehouseCosts.PostageCents, &r.PrintRunID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &r, err
}

func (s *Store) GetRequest(ctx context.Context, id int64) (*Request, error) {
	r, err := scanRequest(s.pool.QueryRow(ctx, requestSelect+` WHERE r.id = $1`, id))
	if err != nil {
		return nil, err
	}
	return r, s.attachLines(ctx, []*Request{r})
}

func (s *Store) ListRequestsByUser(ctx context.Context, userID int64) ([]*Request, error) {
	return s.listRequests(ctx, requestSelect+` WHERE r.user_id = $1 ORDER BY r.created_at DESC`, userID)
}

// ListRequests lists all requests, optionally filtered by status ("" = all).
func (s *Store) ListRequests(ctx context.Context, status swag.Status) ([]*Request, error) {
	return s.listRequests(ctx, requestSelect+` WHERE $1 = '' OR r.status = $1 ORDER BY r.created_at DESC LIMIT 5000`, string(status))
}

// ListOpenRequests lists pending and awaiting_payment requests, newest first.
func (s *Store) ListOpenRequests(ctx context.Context) ([]*Request, error) {
	return s.listRequests(ctx, requestSelect+` WHERE r.status IN ('pending', 'awaiting_payment') ORDER BY r.created_at DESC LIMIT 5000`)
}

// RequestStatusCounts returns the number of requests in each status, plus "open"
// (pending + awaiting_payment) and "" (all).
func (s *Store) RequestStatusCounts(ctx context.Context) (map[string]int, error) {
	counts := map[string]int{
		"":                 0,
		"open":             0,
		"pending":          0,
		"awaiting_payment": 0,
		"dispatched":       0,
		"rejected":         0,
		"cancelled":        0,
	}
	rows, err := s.pool.Query(ctx, `SELECT status, count(*) FROM swag_requests GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		counts[st] = n
		counts[""] += n
		if st == string(swag.StatusPending) || st == string(swag.StatusAwaitingPayment) {
			counts["open"] += n
		}
	}
	return counts, rows.Err()
}

// ListDispatchedSince is every request shipped at or after since, oldest first.
func (s *Store) ListDispatchedSince(ctx context.Context, since time.Time) ([]*Request, error) {
	return s.listRequests(ctx, requestSelect+` WHERE r.status = 'dispatched' AND r.dispatched_at >= $1 ORDER BY r.dispatched_at`, since)
}

func (s *Store) listRequests(ctx context.Context, q string, args ...any) ([]*Request, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	reqs, err := collect(rows, func(r pgx.Rows) (*Request, error) { return scanRequest(r) })
	if err != nil {
		return nil, err
	}
	return reqs, s.attachLines(ctx, reqs)
}

func (s *Store) attachLines(ctx context.Context, reqs []*Request) error {
	if len(reqs) == 0 {
		return nil
	}
	ids := make([]int64, len(reqs))
	byID := map[int64]*Request{}
	for i, r := range reqs {
		ids[i] = r.ID
		byID[r.ID] = r
		r.Lines = []RequestLine{}
	}
	rows, err := s.pool.Query(ctx, `
		SELECT ri.request_id, ri.item_id, ri.sku, i.name, ri.variant, ri.quantity, ri.requested_quantity
		FROM swag_request_items ri JOIN items i ON i.id = ri.item_id
		WHERE ri.request_id = ANY($1) ORDER BY i.sort_order, i.name, ri.sku`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var rid int64
		var l RequestLine
		if err := rows.Scan(&rid, &l.ItemID, &l.SKU, &l.Name, &l.Variant, &l.Quantity, &l.RequestedQuantity); err != nil {
			return err
		}
		byID[rid].Lines = append(byID[rid].Lines, l)
	}
	return rows.Err()
}

// TransitionRequest moves a request to status `to` if swag.CanTransition allows it.
func (s *Store) TransitionRequest(ctx context.Context, id int64, to swag.Status, adminNote string) (*Request, error) {
	return s.transition(ctx, id, to, `admin_note = CASE WHEN $3 = '' THEN admin_note ELSE $3 END`, adminNote)
}

// CloseRequest rejects or cancels a request, noting whether its shipping
// payment was refunded.
func (s *Store) CloseRequest(ctx context.Context, id int64, to swag.Status, adminNote string, refunded bool) (*Request, error) {
	return s.transition(ctx, id, to, `admin_note = CASE WHEN $3 = '' THEN admin_note ELSE $3 END,
		refunded_at = CASE WHEN $4 THEN now() ELSE refunded_at END,
		refunded_cents = CASE WHEN $4 THEN shipping_fee_cents ELSE refunded_cents END`, adminNote, refunded)
}

// RecordRefund notes that cents of a request's shipping payment went back.
func (s *Store) RecordRefund(ctx context.Context, id int64, cents int) (*Request, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE swag_requests SET refunded_at = now(), refunded_cents = refunded_cents + $2, updated_at = now() WHERE id = $1`, id, cents)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetRequest(ctx, id)
}

// SetInternalNote replaces the admins' own note on a request (Markdown; the requester never sees it).
func (s *Store) SetInternalNote(ctx context.Context, id int64, note string) (*Request, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE swag_requests SET internal_note = $2, updated_at = now() WHERE id = $1`, id, note)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetRequest(ctx, id)
}

// SetStripePayment remembers the card payment started for a request.
func (s *Store) SetStripePayment(ctx context.Context, id int64, paymentIntent string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE swag_requests SET stripe_payment_intent = $2, updated_at = now() WHERE id = $1`, id, paymentIntent)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// MarkPaidByStripe records a card payment and moves the request to review.
func (s *Store) MarkPaidByStripe(ctx context.Context, id int64, paymentIntent string) (*Request, error) {
	return s.transition(ctx, id, swag.StatusPending, `paid_at = now(), stripe_payment_intent = $3`, paymentIntent)
}

// ShipChanges is what an admin changed when shipping: new quantities by SKU
// (0 removes a line), items added that weren't asked for, and a note to the
// requester.
type ShipChanges struct {
	Quantities map[string]int
	Added      []swag.Line
	Note       string
}

// MarkDispatched records the mail.hackclub.com order id and what changed.
func (s *Store) MarkDispatched(ctx context.Context, id int64, theseusOrderID string, ch ShipChanges) (*Request, error) {
	return s.transitionTx(ctx, id, swag.StatusDispatched, func(tx pgx.Tx) error {
		for sku, q := range ch.Quantities {
			if _, err := tx.Exec(ctx, `
				UPDATE swag_request_items SET requested_quantity = coalesce(requested_quantity, quantity), quantity = $3
				WHERE request_id = $1 AND sku = $2 AND quantity <> $3`, id, sku, q); err != nil {
				return err
			}
		}
		for _, l := range ch.Added {
			if _, err := tx.Exec(ctx, `
				INSERT INTO swag_request_items (request_id, item_id, sku, variant, quantity, requested_quantity)
				SELECT $1, i.id, $3, coalesce((SELECT v->>'label' FROM jsonb_array_elements(i.variants) v WHERE v->>'sku' = $3 LIMIT 1), ''), $4, 0
				FROM items i WHERE i.id = $2`, id, l.ItemID, l.SKU, l.Quantity); err != nil {
				return err
			}
		}
		return nil
	}, `dispatched_at = now(), theseus_order_id = $3, admin_note = CASE WHEN $4 = '' THEN admin_note ELSE $4 END`, theseusOrderID, strings.TrimSpace(ch.Note))
}

// ChangeDispatchedLines changes what a dispatched request the warehouse hasn't
// mailed yet ships (quantities by SKU; the warehouse order is changed by hand),
// keeping what was asked for in requested_quantity, and adds note to the
// requester's note as a new paragraph.
func (s *Store) ChangeDispatchedLines(ctx context.Context, id int64, quantities map[string]int, note string) (*Request, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var status swag.Status
	var mailed bool
	err = tx.QueryRow(ctx, `SELECT status, mailed_at IS NOT NULL OR tracking_number <> '' FROM swag_requests WHERE id = $1 FOR UPDATE`, id).Scan(&status, &mailed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	if status != swag.StatusDispatched {
		return nil, fmt.Errorf("%w (%s)", ErrBadTransition, status)
	}
	if mailed {
		return nil, ErrAlreadyMailed
	}
	for sku, q := range quantities {
		if _, err := tx.Exec(ctx, `
			UPDATE swag_request_items SET requested_quantity = coalesce(requested_quantity, quantity), quantity = $3
			WHERE request_id = $1 AND sku = $2 AND quantity <> $3`, id, sku, q); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE swag_requests SET updated_at = now(),
			admin_note = CASE WHEN $2 = '' THEN admin_note WHEN admin_note = '' THEN $2 ELSE admin_note || E'\n\n' || $2 END
		WHERE id = $1`, id, strings.TrimSpace(note)); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetRequest(ctx, id)
}

// UpdateRequestAddress updates the shipping address of an unshipped app request
// (pending or awaiting_payment) without changing its destination country, and
// appends auditNote (when non-empty) to internal_note in the same transaction.
func (s *Store) UpdateRequestAddress(ctx context.Context, id int64, addr swag.Address, auditNote string) (*Request, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var status swag.Status
	var source, country string
	err = tx.QueryRow(ctx, `SELECT status, source, country FROM swag_requests WHERE id = $1 FOR UPDATE`, id).Scan(&status, &source, &country)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	if source != "app" {
		return nil, fmt.Errorf("%w: imported requests ship through the Airtable warehouse base, not from here", ErrBadTransition)
	}
	if status != swag.StatusPending && status != swag.StatusAwaitingPayment {
		return nil, fmt.Errorf("%w: request is %s; only pending or awaiting_payment requests can have their address edited", ErrBadTransition, status)
	}
	if country != addr.Country {
		return nil, fmt.Errorf("%w: destination country cannot be changed (%s -> %s)", ErrBadTransition, country, addr.Country)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE swag_requests SET
			first_name = $2, last_name = $3, line_1 = $4, line_2 = $5,
			city = $6, state = $7, postal_code = $8, country = $9, phone_number = $10,
			internal_note = CASE WHEN $11 = '' THEN internal_note WHEN internal_note = '' THEN $11 ELSE internal_note || E'\n\n' || $11 END,
			updated_at = now()
		WHERE id = $1`,
		id, addr.FirstName, addr.LastName, addr.Line1, addr.Line2,
		addr.City, addr.State, addr.PostalCode, addr.Country, addr.Phone, strings.TrimSpace(auditNote)); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetRequest(ctx, id)
}

// transition's set clause gets args as $3, $4…
func (s *Store) transition(ctx context.Context, id int64, to swag.Status, set string, args ...any) (*Request, error) {
	return s.transitionTx(ctx, id, to, nil, set, args...)
}

// transitionTx runs also in the transaction once the move is allowed.
func (s *Store) transitionTx(ctx context.Context, id int64, to swag.Status, also func(pgx.Tx) error, set string, args ...any) (*Request, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var from swag.Status
	err = tx.QueryRow(ctx, `SELECT status FROM swag_requests WHERE id = $1 FOR UPDATE`, id).Scan(&from)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	if !swag.CanTransition(from, to) {
		return nil, fmt.Errorf("%w (%s -> %s)", ErrBadTransition, from, to)
	}
	if also != nil {
		if err := also(tx); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE swag_requests SET status = $2, updated_at = now(), `+set+` WHERE id = $1`, append([]any{id, to}, args...)...); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetRequest(ctx, id)
}

// SetWarehouseCosts records what mail.hackclub.com charged for a request, and
// when it was mailed. A figure it hasn't given (nil) keeps the one stored.
func (s *Store) SetWarehouseCosts(ctx context.Context, id int64, c theseus.Costs, mailedAt *time.Time) (*Request, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE swag_requests SET warehouse_contents_cents = coalesce($2, warehouse_contents_cents),
			warehouse_labor_cents = coalesce($3, warehouse_labor_cents), warehouse_postage_cents = coalesce($4, warehouse_postage_cents),
			mailed_at = coalesce($5, mailed_at), updated_at = now()
		WHERE id = $1`, id, c.ContentsCents, c.LaborCents, c.PostageCents, mailedAt)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetRequest(ctx, id)
}

func (s *Store) SetTracking(ctx context.Context, id int64, tracking, carrier string) (*Request, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE swag_requests SET tracking_number = $2, carrier = $3, updated_at = now() WHERE id = $1`, id, tracking, carrier)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetRequest(ctx, id)
}

// ---- author submissions ----

type Submission struct {
	ID          int64     `json:"id"`
	UserID      int64     `json:"user_id"`
	UserEmail   string    `json:"user_email,omitempty"`
	Program     string    `json:"program"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Kind        string    `json:"kind"`
	FileURL     string    `json:"file_url"`
	Quantity    int       `json:"quantity"`
	Status      string    `json:"status"`
	AdminNote   string    `json:"admin_note"`
	SKU         string    `json:"sku"`
	CreatedAt   time.Time `json:"created_at"`

	// Its canonical print run, Slack DMs, and the first shipment (how many, where), as on print requests.
	PrintRunID      *int64          `json:"print_run_id,omitempty"`
	PrintStage      swag.PrintStage `json:"print_stage,omitempty"`
	SlackOptIn      bool            `json:"slack_opt_in"`
	InitialQuantity int             `json:"initial_quantity"`
	Address         *swag.Address   `json:"address"`
	Deadline        string          `json:"deadline"`
}

const submissionSelect = `
	SELECT s.id, s.user_id, u.email, s.program, s.title, s.description, s.kind, s.file_url, s.quantity,
		s.status, s.admin_note, s.sku, s.created_at,s.slack_opt_in,s.initial_quantity,s.address,s.deadline
	FROM author_submissions s JOIN users u ON u.id = s.user_id`

func scanSubmission(row pgx.Row) (*Submission, error) {
	var s Submission
	err := row.Scan(&s.ID, &s.UserID, &s.UserEmail, &s.Program, &s.Title, &s.Description, &s.Kind, &s.FileURL, &s.Quantity,
		&s.Status, &s.AdminNote, &s.SKU, &s.CreatedAt, &s.SlackOptIn, &s.InitialQuantity, &s.Address, &s.Deadline)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &s, mapErr(err)
}

func (s *Store) CreateSubmission(ctx context.Context, sub Submission, messages PrintMessages) (*Submission, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var id int64
	err = tx.QueryRow(ctx, `
		INSERT INTO author_submissions (user_id, program, title, description, kind, file_url, quantity,slack_opt_in,initial_quantity,address,deadline)
		VALUES ($1, $2, $3, $4, $5, $6, $7,$8,$9,$10,$11) RETURNING id`,
		sub.UserID, sub.Program, sub.Title, sub.Description, sub.Kind, sub.FileURL, sub.Quantity, sub.SlackOptIn, sub.InitialQuantity, sub.Address, sub.Deadline).Scan(&id)
	if err != nil {
		return nil, mapErr(err)
	}
	created, err := scanSubmission(tx.QueryRow(ctx, submissionSelect+` WHERE s.id = $1`, id))
	if err != nil {
		return nil, err
	}
	request := PrintRequest{ID: id, UserID: sub.UserID, Product: "custom", Program: sub.Program, Title: sub.Title,
		Note: sub.Description, Quantity: sub.Quantity, FrontURL: sub.FileURL, InitialQuantity: sub.InitialQuantity,
		Address: sub.Address, Deadline: sub.Deadline, SlackOptIn: sub.SlackOptIn, Status: created.Status, CreatedAt: created.CreatedAt}
	if _, err = createPrintRun(ctx, tx, nil, &id, "author", request, messages); err != nil {
		return nil, err
	}
	return created, tx.Commit(ctx)
}

func (s *Store) ListSubmissionsByUser(ctx context.Context, userID int64) ([]*Submission, error) {
	rows, err := s.pool.Query(ctx, submissionSelect+` WHERE s.user_id = $1 ORDER BY s.created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Rows) (*Submission, error) { return scanSubmission(r) })
}

func (s *Store) ListSubmissions(ctx context.Context) ([]*Submission, error) {
	rows, err := s.pool.Query(ctx, submissionSelect+` ORDER BY s.created_at DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Rows) (*Submission, error) { return scanSubmission(r) })
}

// ---- helpers ----

func collect[T any](rows pgx.Rows, scan func(pgx.Rows) (T, error)) ([]T, error) {
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func mapErr(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == "items_use_up_first_unique" {
		return fmt.Errorf("%w: another item already uses up that item first", ErrConflict)
	}
	if errors.As(err, &pg) && pg.Code == "23505" {
		return fmt.Errorf("%w: %s", ErrConflict, pg.Detail)
	}
	if errors.As(err, &pg) && pg.ConstraintName == "items_use_up_first_not_self" {
		return fmt.Errorf("%w: an item can't be used up before itself", ErrConflict)
	}
	if errors.As(err, &pg) && pg.ConstraintName == "items_use_up_first_fkey" {
		return fmt.Errorf("%w: the item to use up first doesn't exist", ErrConflict)
	}
	return err
}

func nonNilInts(xs []int) []int {
	if xs == nil {
		return []int{}
	}
	return xs
}
