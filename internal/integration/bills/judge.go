// Package bills keeps each credit card's bills from fold.money: what is to
// pay, by when, and whether it was paid.
//
// A bill is one of fold's billing cycles (fold.Cycle). It opens when its
// statement reaches fold, and closes on proof that it was paid:
//
//   - the payments fold linked to the card since the statement cover it; or
//   - the bill left bank accounts since the statement, in one payment or in
//     two to four, to the paisa or less than a rupee over; or
//   - it was marked as paid in fold's app; or
//   - fold calls it paid, and knows of no payment that says otherwise.
//
// What a bank asks for is the bill less the refunds that have reached the card
// since, so paying that counts too.
//
// The second is what makes it work: fold links the payments it recognises (the
// bill network's) and misses a card paid from a UPI app, which it goes on
// counting as owed. Such a payment says it paid a card, but not which (the
// card's own app has its name), so it is this card's by its amount alone. One
// payment counts if it went to a card, or its amount is too particular to be
// anything but the bill; parts, if each went to a card and together they come
// to an amount that particular, from no more than eight that could be parts.
// Neither the parts nor what they come to may be what another card's bill
// asked for.
//
// Paying more counts only when fold linked the payment to the card. A round
// amount a little over the bill is just what a part of another card's payment
// looks like.
//
// What proves nothing: a refund by itself (a released card hold looks the
// same); an amount another card's bill asks for too; a small or round one, or
// a price, to someone who isn't a card; a payment on the statement's own day,
// which the statement may have counted; and one that came back, or only went to
// another account of one's own.
//
// A statement that never comes says nothing either: banks send one even for
// nothing, so it means that fold has lost sight of the card. What it saw spent
// isn't the bill, and paying that much isn't paying it.
//
// A bill wrongly closed costs a late fee; one wrongly left open costs a tap.
package bills

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/rounakdatta/texas-fold-em/internal/integration/fold"
)

// Status is where a bill stands.
type Status string

const (
	Upcoming Status = "upcoming" // its statement isn't in yet
	Due      Status = "due"      // to pay
	Unseen   Status = "unseen"   // its statement is days late: to look up, and pay
	Paid     Status = "paid"
	Settled  Status = "settled" // nothing to pay
	Carried  Status = "carried" // not seen paid, and part of a newer statement
)

// Open says the bill still wants something done.
func (s Status) Open() bool { return s == Due || s == Unseen }

const (
	day       = 24 * time.Hour
	lateAfter = 4 * day  // from since: a statement reaches fold a day or two after its date
	watchFor  = 10 * day // a payment can still come back days later
	giveUp    = 75 * day // by then a newer statement has an unpaid bill, unless the card is no longer used
)

// Bill is one billing cycle of a card.
type Bill struct {
	ID            string // fold's cycle
	CardID        string
	CardInUse     bool   // fold has the card, and it isn't closed; not kept
	Name          string // "Kestrel Sky card"
	StatementDate string // dates are YYYY-MM-DD in IST, "" for none
	DueDate       string
	Paise         int64 // what the statement asks for; what was spent, until it is in
	MinimumPaise  int64
	Status        Status
	StatusAt      time.Time
	PaidOn        string
	Payments      []Payment // what paid it, or some of it
	Cycle         fold.Cycle
}

// Payment is a bank debit that went towards a bill.
type Payment struct {
	UUID  string `json:"uuid"` // fold's transaction
	On    string `json:"on"`
	Paise int64  `json:"paise"`
	To    string `json:"to"`
}

// Left is what is still to pay, as far as is known.
func (b *Bill) Left() int64 {
	left := b.Paise
	for _, p := range b.Payments {
		left -= p.Paise
	}
	return left
}

// since is the start of the day after the statement's: what is paid from then
// on pays it.
func (b *Bill) since() time.Time {
	t, _ := time.ParseInLocation(time.DateOnly, b.StatementDate, ist)
	return t.AddDate(0, 0, 1)
}

// in: its statement has reached fold, and fold could read it. (One for nothing
// comes as paid. One for nothing that isn't is one whose amount fold missed.)
func (b *Bill) in() bool {
	return b.Cycle.StatementArrived && (b.Cycle.TotalDue != 0 || b.Cycle.Paid)
}

// standing is where the bill is before any payment is looked for.
func (b *Bill) standing(now time.Time) Status {
	switch late := now.Sub(b.since()) > lateAfter; {
	case b.in() && b.Paise > 0:
		return Due
	case b.in() || late && b.Paise <= 0 && !b.CardInUse:
		return Settled
	case late:
		return Unseen
	}
	return Upcoming
}

// calledPaid: fold has it as paid, with nothing left over.
func (b *Bill) calledPaid() bool {
	return b.in() && b.Cycle.Paid && paise(b.Cycle.LeftToPay) <= 0
}

// final: nothing will change it any more.
func (b *Bill) final(now time.Time) bool {
	closed := (b.Status == Paid || b.Status == Carried) && now.Sub(b.StatusAt) > watchFor
	return closed || b.Status != "" && now.Sub(b.since()) > giveUp
}

// move is money that moved, as far as a bill cares.
type move struct {
	uuid      string
	at        time.Time
	paise     int64
	bank      bool   // on a bank account, rather than a card
	out       bool   // leaving it, rather than coming in
	account   string // fold's id for it
	card      string // the card fold linked the payment to, if any
	to        string // the other side's name
	narration string
	named     bool // it has the name of a card's holder on it
	twice     bool // fold may have it twice
}

// judge settles where each bill stands. bills and moves come oldest first;
// the moves go back to the oldest statement still in question.
func judge(bills []*Bill, moves []move, now time.Time) {
	back, own := returned(moves), toSelf(moves)
	stands := func(payment string) bool { return back[payment].IsZero() && !own[payment] }
	// covered: its payments come to what the bill asks for, or to more than
	// all of it.
	covered := func(b *Bill) bool {
		left := b.Left()
		return len(b.Payments) > 0 && (left <= 0 || asked(moves, b, b.Paise, b.Paise-left, now))
	}

	taken := map[string]bool{} // a payment pays one bill
	var open []*Bill
	for _, b := range bills {
		// Payments that covered a bill are proof for good: fold losing sight of
		// one later, or finding another refund, doesn't make it owed again. One
		// that comes back does, and so does a statement that asks for more.
		proven := b.Status == Paid && len(b.Payments) > 0 && b.Left() <= slices.Max(refunds(moves, b, now)) &&
			!slices.ContainsFunc(b.Payments, func(p Payment) bool { return !stands(p.UUID) })
		if proven || b.final(now) {
			for _, p := range b.Payments {
				taken[p.UUID] = true
			}
			continue
		}
		b.Status, b.Payments = b.standing(now), nil
		if b.Status.Open() {
			open = append(open, b)
		} else {
			b.PaidOn = ""
		}
	}
	take := func(b *Bill, m move) {
		taken[m.uuid] = true
		b.Payments = append(b.Payments, Payment{UUID: m.uuid, On: m.at.In(ist).Format(time.DateOnly), Paise: m.paise, To: m.to})
	}

	// Each open bill, what it takes to judge it, and the payments fold linked
	// to its card.
	type judging struct {
		*Bill
		next    *Bill                                // the card's next statement
		counts  func(move) bool                      // a payment that may have paid it
		fits    func(paise int64, by time.Time) bool // what was left to pay by then
		bounced func(move) bool
		linked  bool
	}
	var js []judging
	for _, b := range open {
		fits := func(paise int64, by time.Time) bool {
			return asked(moves, b, b.Left(), paise, by) || asked(moves, b, b.Paise, paise, by)
		}
		// bounced: a payment that came back, and may have been for this bill: by
		// fold's link, by its amount, or as one to a card.
		bounced := func(m move) bool {
			return !back[m.uuid].IsZero() && !own[m.uuid] && !m.at.Before(b.since()) &&
				(m.card == b.CardID || m.card == "" && (toCard(m, b) || asked(moves, b, b.Paise, m.paise, m.at)))
		}
		// The card's next statement asks for whatever is unpaid by then. Not for
		// a payment it still took as good, that came back later.
		var next *Bill
		for _, o := range bills {
			if next == nil && o.CardID == b.CardID && o.in() && o.StatementDate > b.StatementDate &&
				!slices.ContainsFunc(moves, func(m move) bool {
					return bounced(m) && m.at.Before(o.since()) && back[m.uuid].After(o.since())
				}) {
				next = o
			}
		}
		// counts: a payment that stands, made between the two.
		counts := func(m move) bool {
			return b.in() && m.bank && m.out && stands(m.uuid) && !taken[m.uuid] &&
				!m.at.Before(b.since()) && (next == nil || m.at.Before(next.since()))
		}

		for _, m := range moves {
			if m.card == b.CardID && counts(m) {
				take(b, m)
			}
		}
		// linked: fold knows of a payment to the card, perhaps one that the
		// statement had counted, so calling the bill paid may rest on that.
		linked := len(b.Payments) > 0 || slices.ContainsFunc(moves, func(m move) bool {
			return m.card == b.CardID && m.at.Before(b.since()) && !m.at.Before(b.since().Add(-day))
		})
		js = append(js, judging{b, next, counts, fits, bounced, linked})
	}

	// asks: another card's bill asked for as much by then: of all of it, or of
	// what the payments fold linked to it left.
	left := map[*Bill]int64{}
	for _, o := range bills {
		left[o] = o.Paise
		for _, p := range o.Payments {
			if i := slices.IndexFunc(moves, func(m move) bool { return m.uuid == p.UUID }); i >= 0 && moves[i].card == o.CardID {
				left[o] -= p.Paise
			}
		}
	}
	asks := func(b *Bill, paise int64, by time.Time) bool {
		return slices.ContainsFunc(bills, func(o *Bill) bool {
			age := by.Sub(o.since())
			return o.CardID != b.CardID && age >= 0 && age < giveUp &&
				(asked(moves, o, o.Paise, paise, by) || asked(moves, o, left[o], paise, by))
		})
	}
	// Then what was left, paid at once: so particular an amount that it can
	// only be the bill, or one to a card.
	for _, j := range js {
		if i := slices.IndexFunc(moves, func(m move) bool {
			return m.card == "" && j.counts(m) && (telling(m.paise) || toCard(m, j.Bill)) &&
				j.fits(m.paise, m.at) && !asks(j.Bill, m.paise, m.at)
		}); i >= 0 {
			take(j.Bill, moves[i])
		}
	}
	// Or in parts: payments to a card that come to a particular amount together.
	// Among more than a few, some would come to it by chance.
	for _, j := range js {
		if covered(j.Bill) {
			continue
		}
		var pool []move
		for _, m := range moves {
			if m.card == "" && m.paise < j.Paise && j.counts(m) && toCard(m, j.Bill) && !asks(j.Bill, m.paise, m.at) {
				pool = append(pool, m)
			}
		}
		if len(pool) > 8 {
			continue
		}
		for _, m := range parts(pool, func(sum int64, by time.Time) bool {
			return telling(sum) && j.fits(sum, by) && !asks(j.Bill, sum, by)
		}) {
			take(j.Bill, m)
		}
	}

	for _, j := range js {
		switch b := j.Bill; {
		case covered(b):
			b.Status, b.PaidOn = Paid, ""
			for _, p := range b.Payments {
				b.PaidOn = max(b.PaidOn, p.On)
			}
		case (b.Cycle.MarkedPaid || b.calledPaid() && !j.linked) && !slices.ContainsFunc(moves, j.bounced):
			b.Status, b.PaidOn = Paid, cmp.Or(b.PaidOn, dateOf(b.Cycle.UpdatedAt))
		default:
			b.PaidOn = ""
			if j.next != nil && b.DueDate < now.In(ist).Format(time.DateOnly) {
				b.Status = Carried
			}
		}
	}
	// Of two statements that never came, the newer speaks for both.
	for i, b := range open {
		if b.Status == Unseen && slices.ContainsFunc(open[i+1:], func(o *Bill) bool { return o.CardID == b.CardID && o.Status.Open() }) {
			b.Status = Carried
		}
	}
}

// refunds lists what had come back on the card between the statement and by,
// as running totals from nothing: the newest may not have counted yet.
func refunds(moves []move, b *Bill, by time.Time) []int64 {
	sums := []int64{0}
	for _, m := range moves {
		if m.account == b.CardID && !m.out && !m.at.Before(b.since()) && m.at.Before(by) {
			sums = append(sums, sums[len(sums)-1]+m.paise)
		}
	}
	return sums
}

// asked: paise is what the bank asked for by then, of a bill of so much: that
// less the refunds since.
func asked(moves []move, b *Bill, of, paise int64, by time.Time) bool {
	return slices.ContainsFunc(refunds(moves, b, by), func(back int64) bool { return settles(paise, of-back) })
}

// settles: paid is what was owed, to the paisa or less than a rupee over, as
// paying 4,268 for 4,267.60 is.
func settles(paid, owed int64) bool { return owed > 0 && paid >= owed && paid-owed < 100 }

// parts finds the fewest payments, two to four, that pay a bill together, and
// of as many the soonest done; none if none do.
func parts(pool []move, pay func(sum int64, by time.Time) bool) []move {
	var best, set []move
	var try func(from int, sum int64)
	try = func(from int, sum int64) {
		if n := len(set); n >= 2 && (best == nil || n < len(best) || n == len(best) && set[n-1].at.Before(best[n-1].at)) && pay(sum, set[n-1].at) {
			best = slices.Clone(set)
		}
		for i := from; i < len(pool) && len(set) < 4; i++ {
			set = append(set, pool[i])
			try(i+1, sum+pool[i].paise)
			set = set[:len(set)-1]
		}
	}
	try(0, 0)
	return best
}

// telling: an amount so particular that only the bill explains it, so not a
// small one, a round one or a price (1,499). Tried on a year of real payments,
// an amount like this matched one that had nothing to do with the bill once in
// some three thousand; a small whole one, once in fifteen.
func telling(paise int64) bool {
	rupees := paise / 100
	return paise%100 != 0 || rupees >= 1000 && rupees%50 != 0 && rupees%50 != 49
}

// cardBill is how banks write a card's bill: a UPI app's "CREDITCARD@…"
// ("****CARD@…" when masked), or a card payment of their own.
var cardBill = regexp.MustCompile(`(?i)(credit|\*)card@|\bcrd-pmnt\b`)

func paysCard(m move) bool {
	return cardBill.MatchString(m.narration) || strings.Contains(strings.ToLower(m.to), "credit card")
}

// toCard: a payment that says it paid a card, or went to one with the card's
// name, as its own app's has.
func toCard(m move, b *Bill) bool {
	card := strings.TrimSuffix(words(b.Name), "card ")
	return paysCard(m) || strings.TrimSpace(card) != "" && strings.Contains(words(m.to), card)
}

// words is s in lower case, its words alone, each between spaces.
func words(s string) string {
	return " " + strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ") + " "
}

// toSelf finds the debits that only went to another of one's own accounts:
// with one's own name on them, or as much reaching one within a day. Never one
// that says it paid a card.
func toSelf(moves []move) map[string]bool {
	own := map[string]bool{}
	for _, m := range moves {
		own[m.uuid] = m.bank && m.out && m.card == "" && !paysCard(m) &&
			(m.named || slices.ContainsFunc(moves, func(in move) bool {
				return in.bank && !in.out && in.account != m.account && in.paise == m.paise && in.at.Sub(m.at).Abs() < day
			}))
	}
	return own
}

var (
	reversal  = regexp.MustCompile(`(?i)\b(rev|rvsl|revers\w*|return\w*|refund\w*|failed)\b`)
	reference = regexp.MustCompile(`\d{9,}`)
)

// returned finds the payments that came back, and when: the same amount into
// any of one's accounts with the payment's own reference (a transfer between
// them reads like that too), which undoes that one alone, so a bill paid again
// after a failure is paid; or into the same account within days, calling
// itself a reversal, which may undo any such payment before it, so none of
// them is taken as good.
func returned(moves []move) map[string]time.Time {
	back := map[string]time.Time{}
	for _, in := range moves {
		if !in.bank || in.out {
			continue
		}
		refs, hits := reference.FindAllString(in.narration, -1), []string(nil)
		for _, m := range moves {
			if !m.out || m.paise != in.paise || !back[m.uuid].IsZero() {
				continue
			}
			if slices.ContainsFunc(refs, func(ref string) bool { return strings.Contains(m.narration, ref) }) {
				hits = []string{m.uuid}
				break
			}
			if m.account == in.account && !m.at.After(in.at) && in.at.Sub(m.at) <= watchFor && reversal.MatchString(in.narration) {
				hits = append(hits, m.uuid)
			}
		}
		for _, hit := range hits {
			back[hit] = in.at
		}
	}
	return back
}
