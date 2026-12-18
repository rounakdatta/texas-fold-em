package bills

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/rounakdatta/texas-fold-em/internal/integration/fold"
)

// Syncer keeps the bills table current with fold.money. It only reads fold.
type Syncer struct {
	db  *sql.DB
	fc  *fold.Client
	log *slog.Logger
	now func() time.Time
}

// NewSyncer constructs a Syncer.
func NewSyncer(db *sql.DB, fc *fold.Client, log *slog.Logger) *Syncer {
	return &Syncer{db: db, fc: fc, log: log.With("component", "bills"), now: time.Now}
}

// Run looks at once and then every so often, until ctx ends. A look that fails
// changes nothing; the next one catches up.
func (s *Syncer) Run(ctx context.Context, every time.Duration) {
	s.log.Info("keeping the bills", "interval", every)
	tick := time.NewTimer(0)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		look, cancel := context.WithTimeout(ctx, 2*time.Minute)
		if err := s.Sync(look); err != nil && ctx.Err() == nil {
			s.log.Warn("bills not checked", "err", err)
		}
		cancel()
		tick.Reset(every)
	}
}

// Sync reads the cards' billing cycles, and the money that moved since the
// oldest statement still in question, and settles where every bill stands.
func (s *Syncer) Sync(ctx context.Context) error {
	now := s.now()
	cards, err := s.fc.ListCards(ctx)
	if err != nil {
		return err
	}
	bills, err := load(ctx, s.db)
	if err != nil {
		return err
	}
	if len(bills) > 0 && !slices.ContainsFunc(cards, func(c fold.Card) bool { return len(c.Cycles) > 0 }) {
		return errors.New("fold lists no bills at all, though it did before")
	}
	bills = merge(bills, cards, now)

	var moves []move
	if since, ok := oldest(bills, now); ok {
		if moves, err = s.moves(ctx, since); err != nil {
			return err
		}
		for i := range moves {
			moves[i].named = slices.ContainsFunc(cards, func(c fold.Card) bool {
				return c.HolderName != "" && strings.Contains(strings.ToLower(moves[i].narration), strings.ToLower(c.HolderName))
			})
		}
	}
	banks, err := s.fc.BanksAsOf(ctx)
	if err != nil {
		s.log.Warn("can't tell how fresh fold's bank data is", "err", err)
	}

	was := make(map[string]Status, len(bills))
	for _, b := range bills {
		was[b.ID] = b.Status
	}
	judge(bills, moves, now)
	return s.save(ctx, bills, was, now, banks)
}

// merge brings the bills up to date with the cards' cycles, adds the new ones,
// and puts them in the order of their statements. (fold lists a card's last
// two cycles; the older ones are kept as it last sent them.)
func merge(bills []*Bill, cards []fold.Card, now time.Time) []*Bill {
	byID, inUse := map[string]*Bill{}, map[string]bool{}
	for _, b := range bills {
		byID[b.ID] = b
	}
	for _, card := range cards {
		inUse[card.ID] = !card.IsClosed
		for _, c := range card.Cycles {
			if c.StatementDate == "" || c.UUID == "" {
				continue // a card too new to have a statement date yet
			}
			b := byID[c.UUID]
			if b == nil {
				b = &Bill{ID: c.UUID, StatementDate: c.StatementDate}
				if now.Sub(b.since()) > giveUp {
					continue // over long before it was first seen
				}
				bills = append(bills, b)
			}
			b.CardID, b.Name, b.Product, b.StatementDate, b.Cycle = card.ID, cardName(card.Account), product(card.Account), c.StatementDate, c
			b.DueDate, b.MinimumPaise, b.Paise = dateOf(c.DueDate), paise(c.MinimumDue), paise(c.Spent)
			if b.in() {
				b.Paise = paise(c.TotalDue)
			}
		}
	}
	for _, b := range bills {
		b.CardInUse = inUse[b.CardID]
	}
	slices.SortStableFunc(bills, func(a, b *Bill) int { return strings.Compare(a.StatementDate, b.StatementDate) })
	return bills
}

// cardName is what a person calls the card: the name they gave it in fold, or
// its product's.
func cardName(a fold.Account) string {
	name := cmp.Or(strings.TrimSpace(a.Nickname), product(a))
	if strings.HasSuffix(strings.ToLower(name), " card") {
		return name
	}
	return name + " card"
}

// product is fold's name for the card: the bank and the product, once where
// they are the same word.
func product(a fold.Account) string {
	name := strings.TrimSpace(strings.TrimSuffix(a.Name, "****"+a.LastFour))
	if maker, product, ok := strings.Cut(name, " "); ok && strings.EqualFold(maker, product) {
		return product
	}
	return name
}

// oldest is the day of the first statement whose payment is still in question.
func oldest(bills []*Bill, now time.Time) (time.Time, bool) {
	for _, b := range bills {
		if !b.final(now) && b.standing(now) == Due {
			return b.since().Add(-day), true
		}
	}
	return time.Time{}, false
}

// moves reads fold's transactions back to since, oldest first.
func (s *Syncer) moves(ctx context.Context, since time.Time) ([]move, error) {
	const page, most = 100, 40
	var moves []move
	after := ""
	for range most {
		resp, err := s.fc.ListTransactionsAfter(ctx, page, after)
		if err != nil {
			return nil, err
		}
		for _, raw := range resp.Data.RawTransactions {
			m, err := readMove(raw)
			if err != nil {
				return nil, err
			}
			if m.at.Before(since) { // fold sends the newest first
				slices.Reverse(moves)
				return moves, nil
			}
			// Some it has twice, up to a day or so apart.
			if !slices.ContainsFunc(moves, func(o move) bool {
				return (o.twice || m.twice) && o.account == m.account && o.out == m.out && o.paise == m.paise && o.narration == m.narration
			}) {
				moves = append(moves, m)
			}
		}
		if after = resp.Data.After; after == "" {
			slices.Reverse(moves)
			return moves, nil
		}
	}
	return nil, fmt.Errorf("more than %d transactions since %s", page*most, since.Format(time.DateOnly))
}

func readMove(raw json.RawMessage) (move, error) {
	var t struct {
		UUID      string  `json:"uuid"`
		Amount    float64 `json:"amount"`
		At        string  `json:"txn_timestamp"`
		Mode      string  `json:"mode"`
		Type      string  `json:"type"`   // OUTGOING | INCOMING
		Source    string  `json:"source"` // BANK | CREDIT_CARD
		AccountID string  `json:"account_id"`
		Narration string  `json:"narration"`
		Merchant  struct {
			Name string `json:"name"`
		} `json:"merchant"`
		PaidCard string `json:"linked_cc_account_id_for_bill"`
		Twice    bool   `json:"is_possible_duplicate"`
	}
	if err := json.Unmarshal(raw, &t); err != nil {
		return move{}, fmt.Errorf("read a transaction: %w", err)
	}
	at, err := time.Parse(time.RFC3339Nano, t.At)
	if err != nil {
		return move{}, fmt.Errorf("read a transaction's time: %w", err)
	}
	to := t.Merchant.Name
	if to == "" {
		to = fold.ExtractMerchant(t.Narration, t.Mode)
	}
	return move{
		uuid: t.UUID, at: at, paise: paise(t.Amount), bank: t.Source == "BANK", out: t.Type == "OUTGOING",
		account: t.AccountID, card: t.PaidCard, to: to, narration: t.Narration, twice: t.Twice,
	}, nil
}

// ist is the time zone of every date here.
var ist = time.FixedZone("IST", 5*60*60+30*60)

// dateOf is the day a time of fold's falls on, "" for none.
func dateOf(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return ""
	}
	return t.In(ist).Format(time.DateOnly)
}

func paise(rupees float64) int64 { return int64(math.Round(rupees * 100)) }

// load reads every bill. There are a few dozen a year.
func load(ctx context.Context, db *sql.DB) ([]*Bill, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT cycle_uuid, card_id, name, statement_date, due_date, amount_paise, minimum_paise,
		       status, status_at, paid_on, payments, raw_payload
		FROM bills ORDER BY statement_date, cycle_uuid`)
	if err != nil {
		return nil, fmt.Errorf("read the bills: %w", err)
	}
	defer rows.Close()
	var bills []*Bill
	for rows.Next() {
		var b Bill
		var at, payments, raw string
		if err := rows.Scan(&b.ID, &b.CardID, &b.Name, &b.StatementDate, &b.DueDate, &b.Paise, &b.MinimumPaise,
			&b.Status, &at, &b.PaidOn, &payments, &raw); err != nil {
			return nil, fmt.Errorf("read the bills: %w", err)
		}
		var errs [3]error
		b.StatusAt, errs[0] = time.Parse(time.RFC3339, at)
		errs[1] = json.Unmarshal([]byte(payments), &b.Payments)
		errs[2] = json.Unmarshal([]byte(raw), &b.Cycle)
		if err := errors.Join(errs[:]...); err != nil {
			return nil, fmt.Errorf("read bill %s: %w", b.ID, err)
		}
		b.Cycle.Raw = json.RawMessage(raw)
		bills = append(bills, &b)
	}
	return bills, rows.Err()
}

// save writes the bills and the look itself, and each change of status to the
// audit log.
func (s *Syncer) save(ctx context.Context, bills []*Bill, was map[string]Status, now, banks time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save the bills: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, b := range bills {
		if b.Status != was[b.ID] {
			b.StatusAt = now
			s.log.Info("bill", "id", b.ID, "was", was[b.ID], "is", b.Status)
			if _, err := tx.ExecContext(ctx, `INSERT INTO audit_log (actor, action, notes) VALUES ('system', 'bill_status', ?)`,
				fmt.Sprintf("%s, statement of %s: %s -> %s", b.Name, b.StatementDate, orNew(was[b.ID]), b.Status)); err != nil {
				return fmt.Errorf("save the bills: %w", err)
			}
		}
		payments, err := json.Marshal(append([]Payment{}, b.Payments...))
		if err != nil {
			return fmt.Errorf("save the bills: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO bills (cycle_uuid, card_id, name, statement_date, due_date, amount_paise, minimum_paise,
			                   status, status_at, paid_on, payments, raw_payload)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (cycle_uuid) DO UPDATE SET
			    card_id = excluded.card_id, name = excluded.name, statement_date = excluded.statement_date,
			    due_date = excluded.due_date, amount_paise = excluded.amount_paise, minimum_paise = excluded.minimum_paise,
			    status = excluded.status, status_at = excluded.status_at, paid_on = excluded.paid_on,
			    payments = excluded.payments, raw_payload = excluded.raw_payload`,
			b.ID, b.CardID, b.Name, b.StatementDate, b.DueDate, b.Paise, b.MinimumPaise,
			b.Status, stamp(b.StatusAt), b.PaidOn, string(payments), string(b.Cycle.Raw)); err != nil {
			return fmt.Errorf("save the bills: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO bill_checks (id, checked_at, banks_as_of) VALUES (1, ?, ?)
		ON CONFLICT (id) DO UPDATE SET checked_at = excluded.checked_at,
		    banks_as_of = CASE excluded.banks_as_of WHEN '' THEN banks_as_of ELSE excluded.banks_as_of END`,
		stamp(now), stamp(banks)); err != nil {
		return fmt.Errorf("save the bills: %w", err)
	}
	return tx.Commit()
}

func orNew(s Status) Status {
	if s == "" {
		return "new"
	}
	return s
}

// stamp is a time as the table keeps it, "" for none.
func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// Look is what the last look at fold left: every bill, oldest first, when
// that was, and how far fold's bank data went then (a payment made later than
// that can't have been seen). Both times are zero before the first look.
type Look struct {
	At        time.Time
	BanksAsOf time.Time
	Bills     []*Bill
}

// Last reads the last look.
func Last(ctx context.Context, db *sql.DB) (Look, error) {
	var l Look
	var at, banks string
	err := db.QueryRowContext(ctx, `SELECT checked_at, banks_as_of FROM bill_checks`).Scan(&at, &banks)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return l, fmt.Errorf("read the last look: %w", err)
	}
	l.At, _ = time.Parse(time.RFC3339, at)
	l.BanksAsOf, _ = time.Parse(time.RFC3339, banks)
	l.Bills, err = load(ctx, db)
	return l, err
}
