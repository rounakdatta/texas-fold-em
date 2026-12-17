package fold

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"
)

// Cycle is one billing cycle of a credit card, and so one bill. fold keeps
// two per card: the one running now, and the one before it, which the last
// statement closed. A cycle keeps its UUID for life: created on a statement
// date as the running one, it becomes the previous one on the next.
//
// TotalDue, MinimumDue and DueDate are empty until the statement has reached
// fold (it reads them off the statement email, a day or two later).
type Cycle struct {
	UUID             string  `json:"uuid"`
	StatementDate    string  `json:"statement_date"`   // "2026-05-22"
	DueDate          string  `json:"payment_due_date"` // "2026-06-11T00:00:00Z"
	TotalDue         float64 `json:"total_amount_due"`
	MinimumDue       float64 `json:"minimum_amount_due"`
	Spent            float64 `json:"amount_spent_this_cycle"`
	LeftToPay        float64 `json:"calculated_payment_due"` // by fold's own reckoning
	StatementArrived bool    `json:"statement_arrived"`
	Paid             bool    `json:"paid"`
	MarkedPaid       bool    `json:"is_manually_reconciled"` // "Mark as paid" in the app
	UpdatedAt        string  `json:"updated_at"`

	Raw json.RawMessage `json:"-"`
}

// parseCycle reads one cycle; nil when fold sent none.
func parseCycle(raw json.RawMessage) (*Cycle, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	c := Cycle{Raw: raw}
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("fold: parse billing cycle: %w", err)
	}
	if _, err := time.Parse(time.DateOnly, c.StatementDate); err != nil && c.StatementDate != "" {
		return nil, fmt.Errorf("fold: parse billing cycle: %w", err)
	}
	return &c, nil
}

// Card is a credit card with its billing cycles, oldest first.
type Card struct {
	Account
	Cycles []Cycle
}

// ListCards returns every credit card with its two billing cycles.
func (c *Client) ListCards(ctx context.Context) ([]Card, error) {
	tok, err := c.userToken(ctx)
	if err != nil {
		return nil, err
	}
	accounts, err := c.listCreditCards(ctx, tok)
	if err != nil {
		return nil, err
	}
	cards := make([]Card, 0, len(accounts))
	for _, a := range accounts {
		var raw struct {
			Running  json.RawMessage `json:"cycle"`
			Previous json.RawMessage `json:"previous_cycle"`
		}
		if err := json.Unmarshal(a.Raw, &raw); err != nil {
			return nil, fmt.Errorf("fold: parse credit card: %w", err)
		}
		card := Card{Account: a}
		for _, r := range []json.RawMessage{raw.Previous, raw.Running} {
			cycle, err := parseCycle(r)
			if err != nil {
				return nil, err
			}
			if cycle != nil {
				card.Cycles = append(card.Cycles, *cycle)
			}
		}
		cards = append(cards, card)
	}
	return cards, nil
}

// BanksAsOf is how far fold's bank data goes: when it last read the linked
// account it read longest ago. fold reads the banks once a day, in the
// morning, so a payment reaches ListTransactions the morning after. Zero when
// no account is being read.
func (c *Client) BanksAsOf(ctx context.Context) (time.Time, error) {
	tok, err := c.userToken(ctx)
	if err != nil {
		return time.Time{}, err
	}
	var resp struct {
		Data struct {
			Accounts []struct {
				LastFetchedAt *time.Time `json:"last_fetched_at"`
				Track         string     `json:"track"` // "ACTIVELY" while fold still reads it
			} `json:"accounts"`
		} `json:"data"`
	}
	if err := c.get(ctx, "/v1/aa/data", url.Values{}, tok, &resp); err != nil {
		return time.Time{}, err
	}
	var oldest time.Time
	for _, a := range resp.Data.Accounts {
		if a.Track != "ACTIVELY" || a.LastFetchedAt == nil {
			continue
		}
		if oldest.IsZero() || a.LastFetchedAt.Before(oldest) {
			oldest = *a.LastFetchedAt
		}
	}
	return oldest, nil
}
