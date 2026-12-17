package ui

// bills.go — GET /api/bills: each card's bills and where they stand
// (package bills), for whatever reminds a person to pay them.

import (
	"net/http"
	"strings"
	"time"

	"github.com/rounakdatta/texas-fold-em/internal/integration/bills"
)

type billsResponse struct {
	// AsOf is the last look at fold; PaymentsAsOf how far its bank data went
	// then: a payment made later can't have been seen. Null before the first.
	AsOf         *time.Time `json:"as_of"`
	PaymentsAsOf *time.Time `json:"payments_as_of"`
	Bills        []billJSON `json:"bills"`
}

type billJSON struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Status   bills.Status `json:"status"`
	Amount   float64      `json:"amount"` // of the statement; spent so far, until it is in
	Left     float64      `json:"left"`   // still to pay
	Minimum  float64      `json:"minimum"`
	Currency string       `json:"currency"`
	// Dates are IST days, "" for none.
	StatementDate string `json:"statement_date"`
	DueDate       string `json:"due_date"`
	PaidOn        string `json:"paid_on"`
	Note          string `json:"note"` // how it was paid, or what is odd about it
}

// handleBills lists the bills that are running, open, or of the last few
// months, oldest first.
func (h *Handler) handleBills(w http.ResponseWriter, r *http.Request) {
	last, err := bills.Last(r.Context(), h.db)
	if err != nil {
		h.log.Error("bills", "err", err)
		h.apiError(w, http.StatusInternalServerError, "couldn't read the bills")
		return
	}
	out := billsResponse{AsOf: timeOrNull(last.At), PaymentsAsOf: timeOrNull(last.BanksAsOf), Bills: []billJSON{}}
	recent := time.Now().AddDate(0, -4, 0).Format(time.DateOnly)
	for _, b := range last.Bills {
		if b.StatementDate < recent && !b.Status.Open() {
			continue
		}
		j := billJSON{
			ID: b.ID, Name: b.Name, Status: b.Status, Currency: "INR",
			Amount: float64(b.Paise) / 100, Minimum: float64(b.MinimumPaise) / 100,
			StatementDate: b.StatementDate, DueDate: b.DueDate, PaidOn: b.PaidOn, Note: billNote(b),
		}
		if b.Status.Open() || b.Status == bills.Upcoming {
			j.Left = float64(b.Left()) / 100
		}
		out.Bills = append(out.Bills, j)
	}
	writeJSON(w, http.StatusOK, out)
}

// billNote says what the status alone doesn't, in a line.
func billNote(b *bills.Bill) string {
	var paid []string
	for _, p := range b.Payments {
		s := formatINR(p.Paise)
		if p.To != "" {
			s += " to " + titleCase(p.To)
		}
		paid = append(paid, s)
	}
	switch {
	case b.Status == bills.Unseen:
		return "Its statement hasn't reached fold"
	case b.Status == bills.Carried:
		return "Part of the card's next statement"
	case b.Status == bills.Settled:
		return "Nothing to pay"
	case b.Status == bills.Paid && len(paid) == 0:
		return "fold has it as paid"
	case b.Status == bills.Due && len(paid) > 0:
		return "Paid so far: " + strings.Join(paid, ", ")
	}
	return strings.Join(paid, ", ")
}

func timeOrNull(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
