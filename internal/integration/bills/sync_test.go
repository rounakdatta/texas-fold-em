package bills_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rounakdatta/texas-fold-em/internal/integration"
	"github.com/rounakdatta/texas-fold-em/internal/integration/bills"
	"github.com/rounakdatta/texas-fold-em/internal/integration/fold"
)

// fakeFold answers the three calls bills make, the way fold does.
type fakeFold struct {
	cards string   // data.accounts
	txns  []string // newest first
	banks string   // data.accounts of /v1/aa/data
	down  string   // a path that answers 500
	asked []string
	seen  func(path string)
}

func (f *fakeFold) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.asked = append(f.asked, r.Method+" "+r.URL.Path)
	if f.seen != nil {
		f.seen(r.URL.Path)
	}
	if f.down != "" && strings.HasSuffix(r.URL.Path, f.down) {
		http.Error(w, "no", http.StatusInternalServerError)
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/credit-cards"):
		fmt.Fprintf(w, `{"data":{"accounts":[%s]}}`, f.cards)
	case strings.HasSuffix(r.URL.Path, "/transactions"):
		from, _ := strconv.Atoi(r.URL.Query().Get("after"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		to, after := min(from+limit, len(f.txns)), ""
		if to < len(f.txns) {
			after = strconv.Itoa(to)
		}
		fmt.Fprintf(w, `{"data":{"transactions":[%s],"after":%q}}`, strings.Join(f.txns[from:to], ","), after)
	case r.URL.Path == "/v1/aa/data":
		fmt.Fprintf(w, `{"data":{"accounts":[%s]}}`, f.banks)
	default:
		http.NotFound(w, r)
	}
}

func cardJSON(id, name string, cycles ...string) string {
	for len(cycles) < 2 {
		cycles = append(cycles, "null")
	}
	return fmt.Sprintf(`{"uuid":%q,"last_four_digits":"4321","nickname":null,"is_closed":false,"payment_network":{"name":"Visa"},
		"credit_card":{"name":%q,"provider":{"name":"Kestrel"}},"cycle":%s,"previous_cycle":%s}`, id, name, cycles[0], cycles[1])
}

func running(id, statement string, spent float64) string {
	return fmt.Sprintf(`{"uuid":%q,"account_id":"c1","statement_date":%q,"minimum_amount_due":0,"total_amount_due":0,"amount_spent_this_cycle":%v,
		"payment_due_date":null,"calculated_payment_due":%v,"paid":false,"statement_arrived":false,"is_manually_reconciled":null,"updated_at":"2026-05-22T00:10:00Z"}`, id, statement, spent, spent)
}

func arrived(id, statement, due string, total float64) string {
	return fmt.Sprintf(`{"uuid":%q,"account_id":"c1","statement_date":%q,"minimum_amount_due":200,"total_amount_due":%v,"amount_spent_this_cycle":%v,
		"payment_due_date":%q,"calculated_payment_due":%v,"paid":false,"statement_arrived":true,"is_manually_reconciled":null,"updated_at":"2026-05-23T08:21:00Z"}`, id, statement, total, total+70, due+"T00:00:00Z", total)
}

func debit(id, at string, rupees float64, narration string) string {
	return fmt.Sprintf(`{"uuid":%q,"amount":%v,"currency":"INR","txn_timestamp":%q,"mode":"OTHERS","type":"OUTGOING","source":"BANK",
		"account_id":"b1","narration":%q,"merchant":{"name":"google india digital"},"linked_cc_account_id_for_bill":null}`, id, rupees, at, narration)
}

type rig struct {
	fold *fakeFold
	db   *integration.DB
	sync *bills.Syncer
	now  time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{fold: &fakeFold{}}
	srv := httptest.NewServer(r.fold)
	t.Cleanup(srv.Close)
	db, err := integration.Open(t.Context(), filepath.Join(t.TempDir(), "staging.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	r.db = db
	token := func(context.Context) (fold.AccessToken, error) {
		return fold.AccessToken{AccessToken: "a", DeviceHash: "d", UserUUID: "u"}, nil
	}
	r.sync = bills.NewSyncer(db.DB, fold.NewClient(srv.URL, token, srv.Client()), slog.New(slog.NewTextHandler(io.Discard, nil)))
	bills.SetClock(r.sync, func() time.Time { return r.now })
	return r
}

// look syncs at a time and reads back what was kept.
func (r *rig) look(t *testing.T, now string) bills.Look {
	t.Helper()
	r.now, _ = time.Parse(time.RFC3339, now)
	if err := r.sync.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	l, err := bills.Last(t.Context(), r.db.DB)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (r *rig) audit(t *testing.T) (notes []string) {
	t.Helper()
	rows, err := r.db.Query(`SELECT notes FROM audit_log WHERE action = 'bill_status' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		notes = append(notes, n)
	}
	return notes
}

func only(t *testing.T, l bills.Look, id string) *bills.Bill {
	t.Helper()
	i := slices.IndexFunc(l.Bills, func(b *bills.Bill) bool { return b.ID == id })
	if i < 0 {
		t.Fatalf("no bill %s", id)
	}
	return l.Bills[i]
}

// One card through a month: spending, statement, payment, and the cycle
// leaving fold's list.
func TestSync_ABillsLife(t *testing.T) {
	r := newRig(t)
	r.fold.banks = `{"track":"ACTIVELY","last_fetched_at":"2026-05-20T03:01:31Z"}`
	r.fold.cards = cardJSON("c1", "Sky", running("may", "2026-05-22", 4268))
	l := r.look(t, "2026-05-20T06:00:00Z")
	b := only(t, l, "may")
	if b.Status != bills.Upcoming || b.Name != "Kestrel Sky card" || b.Paise != 4268_00 || b.DueDate != "" {
		t.Errorf("running: %+v", b)
	}
	if !l.At.Equal(r.now) || l.BanksAsOf.Format(time.RFC3339) != "2026-05-20T03:01:31Z" {
		t.Errorf("looked at %v, banks as of %v", l.At, l.BanksAsOf)
	}
	if slices.ContainsFunc(r.fold.asked, func(s string) bool { return strings.Contains(s, "transactions") }) {
		t.Error("read the transactions with no bill to pay")
	}

	// The statement's day: the cycle is the previous one now, not in yet.
	r.fold.cards = cardJSON("c1", "Sky", running("jun", "2026-06-22", 0), running("may", "2026-05-22", 4268))
	if b = only(t, r.look(t, "2026-05-22T06:00:00Z"), "may"); b.Status != bills.Upcoming {
		t.Errorf("on the day: %v", b.Status)
	}
	r.fold.cards = cardJSON("c1", "Sky", running("jun", "2026-06-22", 50), arrived("may", "2026-05-22", "2026-06-11", 4310.5))
	if b = only(t, r.look(t, "2026-05-23T09:00:00Z"), "may"); b.Status != bills.Due || b.Paise != 4310_50 || b.MinimumPaise != 200_00 || b.DueDate != "2026-06-11" || b.Cycle.TotalDue != 4310.5 {
		t.Errorf("statement in: %+v", b)
	}

	// Paid from an app on 5 June: in fold's next reading of the bank.
	r.fold.txns = []string{
		debit("t3", "2026-06-05T16:00:00Z", 4310.5, "UPI-GOOGLE INDIA DIGITAL-GPAY-CREDITCARD@BANK-112233445566-UPI"),
		debit("t2", "2026-05-30T16:00:00Z", 90, "UPI-TEA"),
		debit("t1", "2026-05-01T16:00:00Z", 4310.5, "UPI-GOOGLE INDIA DIGITAL-GPAY-CREDITCARD@BANK-112233445500-UPI"),
	}
	r.fold.banks = `{"track":"ACTIVELY","last_fetched_at":"2026-06-06T03:01:31Z"},{"track":"ACTIVELY","last_fetched_at":"2026-06-05T03:01:31Z"},{"track":"PAUSED","last_fetched_at":"2026-01-01T03:01:31Z"}`
	l = r.look(t, "2026-06-06T03:15:00Z")
	if b = only(t, l, "may"); b.Status != bills.Paid || b.PaidOn != "2026-06-05" || len(b.Payments) != 1 || b.Payments[0].UUID != "t3" || b.Payments[0].To != "google india digital" {
		t.Errorf("paid: %+v", b)
	}
	if l.BanksAsOf.Format(time.RFC3339) != "2026-06-05T03:01:31Z" {
		t.Errorf("banks as of %v, want the one read longest ago of those still read", l.BanksAsOf)
	}

	// A month on fold lists only the next two cycles; the bill stays as it was.
	r.fold.txns = nil
	r.fold.cards = cardJSON("c1", "Sky", running("jul", "2026-07-22", 10), arrived("jun", "2026-06-22", "2026-07-12", 50))
	l = r.look(t, "2026-06-23T09:00:00Z")
	if b = only(t, l, "may"); b.Status != bills.Paid || b.PaidOn != "2026-06-05" || len(b.Payments) != 1 {
		t.Errorf("a month on: %+v", b)
	}
	if b = only(t, l, "jun"); b.Status != bills.Due {
		t.Errorf("the next bill: %v", b.Status)
	}
	if got, want := r.audit(t), []string{
		"Kestrel Sky card, statement of 2026-05-22: new -> upcoming",
		"Kestrel Sky card, statement of 2026-06-22: new -> upcoming",
		"Kestrel Sky card, statement of 2026-05-22: upcoming -> due",
		"Kestrel Sky card, statement of 2026-05-22: due -> paid",
		"Kestrel Sky card, statement of 2026-06-22: upcoming -> due",
		"Kestrel Sky card, statement of 2026-07-22: new -> upcoming",
	}; !slices.Equal(got, want) {
		t.Errorf("audit:\n%s", strings.Join(got, "\n"))
	}
	for _, a := range r.fold.asked {
		if !strings.HasPrefix(a, "GET ") {
			t.Errorf("fold is only ever read: %s", a)
		}
	}
}

// What fold says of each move counts: the card a payment was for, money back
// on a card, and money back at the bank.
func TestSync_ReadsEveryKindOfMove(t *testing.T) {
	mine := func(bill string) string { // beside one fold has no holder for
		return strings.Replace(cardJSON("c1", "Sky", "null", bill), `{`, `{"holder_name":"Asha R",`, 1) + "," + cardJSON("c2", "Reef")
	}
	may := arrived("may", "2026-05-22", "2026-06-11", 4310.5)
	move := func(id, at, kind, source, account, card string, rupees float64, narration string) string {
		return fmt.Sprintf(`{"uuid":%q,"amount":%v,"txn_timestamp":%q,"type":%q,"source":%q,"account_id":%q,"narration":%q,"linked_cc_account_id_for_bill":%s}`,
			id, rupees, at, kind, source, account, narration, card)
	}
	twice := func(move string) string { return strings.Replace(move, `{`, `{"is_possible_duplicate":true,`, 1) }
	part := func(id, at, account string, rupees float64) string {
		return move(id, at, "OUTGOING", "BANK", account, `"c1"`, rupees, "BILLPAY 112233445566")
	}
	half := func(id, at string) string { return part(id, at, "b1", 2155.25) }
	linked := part("pay", "2026-06-05T16:00:00Z", "b1", 4000)
	for _, c := range []struct {
		name string
		txns []string // newest first
		want bills.Status
	}{
		{"a payment for the card, and a refund on it", []string{linked, move("back", "2026-05-25T16:00:00Z", "INCOMING", "CREDIT_CARD", "c1", "null", 310.5, "SHOES")}, bills.Paid},
		{"a payment for the card, and something bought with it", []string{linked, move("shoes", "2026-05-25T16:00:00Z", "OUTGOING", "CREDIT_CARD", "c1", "null", 310.5, "SHOES")}, bills.Due},
		{"a payment for the card that came back", []string{
			move("again", "2026-06-07T16:00:00Z", "INCOMING", "BANK", "b1", "null", 4310.5, "REFUND 112233445577"),
			move("all", "2026-06-06T16:00:00Z", "OUTGOING", "BANK", "b1", `"c1"`, 4310.5, "BILLPAY 112233445577"),
		}, bills.Due},
		{"a payment that came back on the same day, in the same words", []string{
			move("all", "2026-06-05T18:30:00Z", "OUTGOING", "BANK", "b1", `"c1"`, 4310.5, "BILLPAY 112233445577"),
			twice(move("back", "2026-06-05T18:30:00Z", "INCOMING", "BANK", "b1", "null", 4310.5, "BILLPAY 112233445577")),
		}, bills.Due},
		{"half of it, which fold has twice", []string{half("b", "2026-06-06T16:00:00Z"), twice(half("a", "2026-06-05T12:30:00Z"))}, bills.Due},
		{"half of it, which fold has twice and says so of the later", []string{twice(half("b", "2026-06-06T16:00:00Z")), half("a", "2026-06-05T12:30:00Z")}, bills.Due},
		{"half of it, which fold has twice and says so of both", []string{twice(half("b", "2026-06-05T16:00:00Z")), twice(half("a", "2026-06-05T16:00:00Z"))}, bills.Due},
		{"two halves", []string{half("b", "2026-06-06T16:00:00Z"), half("a", "2026-06-05T12:30:00Z")}, bills.Paid},
		{"two halves that fold isn't sure of", []string{strings.Replace(half("b", "2026-06-06T16:00:00Z"), "5566", "5577", 1), twice(half("a", "2026-06-05T12:30:00Z"))}, bills.Paid},
		{"two halves, from two accounts", []string{half("b", "2026-06-06T16:00:00Z"), twice(part("a", "2026-06-05T12:30:00Z", "b2", 2155.25))}, bills.Paid},
		{"two parts, in the same words", []string{part("b", "2026-06-06T16:00:00Z", "b1", 310.5), twice(part("a", "2026-06-05T12:30:00Z", "b1", 4000))}, bills.Paid},
		{"moved to one's own account", []string{move("all", "2026-06-06T16:00:00Z", "OUTGOING", "BANK", "b1", "null", 4310.5, "IMPS-112233445599-ASHA R-OTHER BANK")}, bills.Due},
		{"moved to somebody else's", []string{move("all", "2026-06-06T16:00:00Z", "OUTGOING", "BANK", "b1", "null", 4310.5, "IMPS-112233445599-SOME AGGREGATOR")}, bills.Paid},
		{"a payment for another card", []string{move("all", "2026-06-06T16:00:00Z", "OUTGOING", "BANK", "b1", `"c2"`, 4310.5, "BILLPAY 112233445577")}, bills.Due},
	} {
		r := newRig(t)
		r.fold.cards, r.fold.txns = mine(may), c.txns
		if b := r.look(t, "2026-06-08T09:00:00Z").Bills[0]; b.Status != c.want {
			t.Errorf("%s: %v, want %v", c.name, b.Status, c.want)
		}
	}

	// The statement's own day is read too: fold's word may rest on a payment of that day.
	called := strings.NewReplacer(`"paid":false`, `"paid":true`, `"calculated_payment_due":4310.5`, `"calculated_payment_due":0`).Replace(may)
	for want, txns := range map[bills.Status][]string{bills.Paid: nil, bills.Due: {part("day", "2026-05-22T06:30:00Z", "b1", 20000)}} {
		r := newRig(t)
		r.fold.cards, r.fold.txns = mine(called), txns
		if b := r.look(t, "2026-05-24T09:00:00Z").Bills[0]; b.Status != want {
			t.Errorf("fold's word, with %d payments on the statement's day: %v, want %v", len(txns), b.Status, want)
		}
	}
}

// Run looks at once, and goes on looking, whatever a look comes to.
func TestRun(t *testing.T) {
	r := newRig(t)
	r.fold.down = "/credit-cards"
	ctx, stop := context.WithCancel(t.Context())
	looks := make(chan struct{})
	r.fold.seen = func(path string) {
		if strings.HasSuffix(path, "/credit-cards") {
			select {
			case looks <- struct{}{}:
			case <-ctx.Done():
			}
		}
	}
	done := make(chan struct{})
	go func() { r.sync.Run(ctx, time.Millisecond); close(done) }()
	for range 3 {
		select {
		case <-looks:
		case <-time.After(5 * time.Second):
			t.Fatal("it stopped looking")
		}
	}
	stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("it outlived its context")
	}
}

// A look that can't see everything says nothing: no bill changes, and the
// time of the last look stays the last good one's.
func TestSync_AFailedLookChangesNothing(t *testing.T) {
	r := newRig(t)
	r.fold.cards = cardJSON("c1", "Sky", "null", arrived("may", "2026-05-22", "2026-06-11", 4268))
	r.fold.banks = `{"track":"ACTIVELY","last_fetched_at":"2026-05-23T03:01:31Z"}`
	good := r.look(t, "2026-05-23T09:00:00Z")

	r.fold.txns = []string{debit("t1", "2026-06-05T16:00:00Z", 4268, "UPI-CREDITCARD@BANK")}
	r.now = r.now.Add(14 * 24 * time.Hour)
	for _, path := range []string{"/credit-cards", "/transactions"} {
		r.fold.down = path
		if err := r.sync.Sync(t.Context()); err == nil {
			t.Errorf("%s down, and the look passed", path)
		}
	}
	r.fold.down = ""
	for what, cards := range map[string]string{
		"no cards":             "",
		"a card with no bills": cardJSON("c1", "Sky"),
		"a date in some shape": cardJSON("c1", "Sky", "null", arrived("may", "22 May 2026", "2026-06-11", 4268)),
	} {
		r.fold.cards = cards
		if err := r.sync.Sync(t.Context()); err == nil {
			t.Errorf("%s, and the look passed", what)
		}
	}
	r.fold.cards = cardJSON("c1", "Sky", "null", arrived("may", "2026-05-22", "2026-06-11", 4268))
	if l, _ := bills.Last(t.Context(), r.db.DB); !l.At.Equal(good.At) || l.Bills[0].Status != bills.Due {
		t.Errorf("after failed looks: at %v, %v", l.At, l.Bills[0].Status)
	}

	// How fresh the banks are is a nicety: the look stands without it.
	r.fold.down = "/aa/data"
	if l := r.look(t, "2026-06-06T09:00:00Z"); l.Bills[0].Status != bills.Paid || !l.BanksAsOf.Equal(good.BanksAsOf) {
		t.Errorf("without the banks' freshness: %v, as of %v", l.Bills[0].Status, l.BanksAsOf)
	}
}

// The payments are read back to the oldest open statement, over as many pages
// as that takes, and no further.
func TestSync_ReadsBackToTheStatement(t *testing.T) {
	r := newRig(t)
	r.fold.cards = cardJSON("c1", "Sky", "null", arrived("may", "2026-05-22", "2026-06-11", 4268))
	day := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	for i := range 450 { // 25 a day, newest first
		r.fold.txns = append(r.fold.txns, debit(fmt.Sprint("t", i), day.Add(-time.Duration(i)*time.Hour*24/25).Format(time.RFC3339), 7, "UPI-TEA"))
	}
	r.fold.txns = append(r.fold.txns, debit("paid", "2026-05-22T19:00:00Z", 4268, "UPI-CREDITCARD@BANK"))
	for i := range 500 {
		r.fold.txns = append(r.fold.txns, debit(fmt.Sprint("old", i), "2026-05-01T16:00:00Z", 4268, "UPI-CREDITCARD@BANK"))
	}
	if b := r.look(t, "2026-06-11T04:00:00Z").Bills[0]; b.Status != bills.Paid || b.Payments[0].UUID != "paid" {
		t.Errorf("%v %v", b.Status, b.Payments)
	}
	pages := func() (n int) {
		for _, a := range r.fold.asked {
			if strings.HasSuffix(a, "/transactions") {
				n++
			}
		}
		r.fold.asked = nil
		return n
	}
	if n := pages(); n != 5 {
		t.Errorf("read %d pages, want 5", n)
	}
	// Paid, it is watched for a while, in case the payment comes back.
	if r.look(t, "2026-06-20T04:00:00Z"); pages() != 5 {
		t.Error("stopped watching a bill just paid")
	}
	if r.look(t, "2026-06-22T04:00:00Z"); pages() != 0 {
		t.Error("still reading for a bill long closed")
	}
}

// The names people know their cards by.
func TestSync_CardNames(t *testing.T) {
	r := newRig(t)
	mine := cardJSON("c3", "Sky", running("z", "2026-05-22", 0))
	mine = strings.Replace(mine, `"nickname":null`, `"nickname":"Travel Card"`, 1)
	r.fold.cards = cardJSON("c1", "Sky", running("x", "2026-05-22", 0)) + "," + cardJSON("c2", "Kestrel", running("y", "2026-05-22", 0)) + "," + mine
	l := r.look(t, "2026-05-20T06:00:00Z")
	for id, want := range map[string]string{"x": "Kestrel Sky card", "y": "Kestrel card", "z": "Travel Card"} {
		if got := only(t, l, id).Name; got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
	// Someone may have no card at all.
	if l := newRig(t).look(t, "2026-05-20T06:00:00Z"); len(l.Bills) != 0 || l.At.IsZero() {
		t.Errorf("with no card: %d bills, looked at %v", len(l.Bills), l.At)
	}
	// A card so new that its cycle has no statement date is no bill yet.
	r.fold.cards = cardJSON("c4", "Sky", `{"uuid":"n","statement_date":null}`)
	if l := r.look(t, "2026-05-20T06:00:00Z"); len(l.Bills) != 3 {
		t.Errorf("%d bills, want the same 3", len(l.Bills))
	}
}

// A payment in the card's own app carries the card's name as fold has it: not
// the one its owner gave it, which may be a shop's.
func TestSync_TheCardsOwnApp(t *testing.T) {
	may := arrived("may", "2026-05-22", "2026-06-11", 4310.5)
	to := func(id, at string, rupees float64, payee string) string {
		return strings.Replace(debit(id, at, rupees, "UPI-"+strings.ToUpper(payee)+"-PAY@BANK-BANK0000001-112233445599-PAY"), "google india digital", payee, 1)
	}
	for _, c := range []struct {
		name, nickname, payee string
		want                  bills.Status
	}{
		{"paid in instalments in its own app", "", "Kestrel Sky Cards", bills.Paid},
		{"one its owner named", "Wren", "Kestrel Sky Cards", bills.Paid},
		{"at a shop with the name its owner gave it", "Wren", "Wren Stores", bills.Due},
	} {
		r := newRig(t)
		r.fold.cards = strings.Replace(cardJSON("c1", "Sky", "null", may), `"nickname":null`, fmt.Sprintf(`"nickname":%q`, c.nickname), 1)
		r.fold.txns = []string{to("b", "2026-06-06T16:00:00Z", 2310.5, c.payee), to("a", "2026-06-05T12:30:00Z", 2000, c.payee)}
		if b := r.look(t, "2026-06-08T09:00:00Z").Bills[0]; b.Status != c.want {
			t.Errorf("%s: %v, want %v", c.name, b.Status, c.want)
		}
	}
}

// A part paid before June's statement comes back after it, so June's doesn't
// ask for it; then June is paid through the bill network. That pays June, not
// May, which is owed the part, look after look.
func TestSync_APartCameBackAndTheNextWasPaid(t *testing.T) {
	r := newRig(t)
	may, jun := arrived("may", "2026-05-22", "2026-06-11", 4268), arrived("jun", "2026-06-22", "2026-07-11", 6468)
	part := debit("p1", "2026-06-19T04:30:00Z", 2000, "UPI-GOOGLE INDIA DIGITAL-GPAY-CREDITCARD@BANK-BANK0000001-112233445566-UPI")
	rest := debit("p2", "2026-06-20T04:30:00Z", 2268, "UPI-GOOGLE INDIA DIGITAL-***********CARD@BANK-BANK0000001-112233445577-UPI")
	back := strings.Replace(strings.Replace(debit("r1", "2026-06-24T04:30:00Z", 2000, "REV-UPI-112233445566-UPI"), "OUTGOING", "INCOMING", 1), `"merchant":{"name":"google india digital"},`, "", 1)
	auto := strings.Replace(debit("a1", "2026-07-05T04:30:00Z", 6468, "BBPS-KESTREL CARD-998877665544"), `"linked_cc_account_id_for_bill":null`, `"linked_cc_account_id_for_bill":"c1"`, 1)

	r.fold.cards, r.fold.txns = cardJSON("c1", "Sky", jun, may), []string{back, rest, part}
	l := r.look(t, "2026-06-25T03:30:00Z")
	if m, j := only(t, l, "may"), only(t, l, "jun"); m.Status != bills.Due || j.Status != bills.Due {
		t.Errorf("25 Jun: may %v, jun %v; want due, due", m.Status, j.Status)
	}
	r.fold.cards = cardJSON("c1", "Sky", running("jul", "2026-07-22", 1500), jun)
	r.fold.txns = append([]string{auto}, r.fold.txns...)
	for _, now := range []string{"2026-07-06T03:30:00Z", "2026-07-06T03:45:00Z", "2026-07-20T03:30:00Z"} {
		l = r.look(t, now)
		if m, j := only(t, l, "may"), only(t, l, "jun"); m.Status != bills.Due || j.Status != bills.Paid {
			t.Errorf("%s: may %v %v, jun %v; want due, paid", now, m.Status, m.Payments, j.Status)
		}
	}
}

// No statement comes for a card that is closed, or gone from fold: that is
// nothing to look up. For one in use it is, spent on or not.
func TestSync_ACardNoLongerUsed(t *testing.T) {
	r := newRig(t)
	inUse := cardJSON("c1", "Sky", running("jun", "2026-06-22", 0), running("may", "2026-05-22", 0))
	other := cardJSON("c2", "Reef", running("x", "2026-06-30", 10))
	for _, c := range []struct {
		name, cards string
		want        bills.Status
	}{
		{"in use", inUse + "," + other, bills.Unseen},
		{"closed", strings.Replace(inUse, `"is_closed":false`, `"is_closed":true`, 1) + "," + other, bills.Settled},
		{"in use again", inUse + "," + other, bills.Unseen},
		{"gone", other, bills.Settled},
	} {
		r.fold.cards = c.cards
		if b := only(t, r.look(t, "2026-05-28T06:00:00Z"), "may"); b.Status != c.want {
			t.Errorf("%s: %v, want %v", c.name, b.Status, c.want)
		}
	}
	if slices.ContainsFunc(r.fold.asked, func(s string) bool { return strings.Contains(s, "transactions") }) {
		t.Error("read the transactions, though none could settle a bill with no statement")
	}
}

// A cycle that was over long before it was first seen is left alone: reading
// back to it could take for ever.
func TestSync_AnAncientCycle(t *testing.T) {
	r := newRig(t)
	r.fold.cards = cardJSON("c1", "Sky", "null", arrived("ancient", "2024-05-22", "2024-06-11", 4268)) + "," +
		cardJSON("c2", "Reef", "null", arrived("may", "2026-05-22", "2026-06-11", 4268))
	if l := r.look(t, "2026-06-06T03:00:00Z"); len(l.Bills) != 1 || l.Bills[0].ID != "may" {
		t.Errorf("%d bills, want only May's", len(l.Bills))
	}
}
