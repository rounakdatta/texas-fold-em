package bills

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/rounakdatta/texas-fold-em/internal/integration/fold"
)

// at reads "2 Jan 15:04" of 2026 in IST.
func at(s string) time.Time {
	t, err := time.ParseInLocation("2 Jan 15:04 2006", s+" 2026", ist)
	if err != nil {
		panic(err)
	}
	return t
}

// bill is a card's bill whose statement is in.
func bill(card, statement string, rupees float64) *Bill {
	return &Bill{
		ID: card + " " + statement, CardID: card, CardInUse: true, Name: card + " card", Product: card, StatementDate: statement, Paise: paise(rupees),
		Cycle: fold.Cycle{StatementArrived: true, TotalDue: rupees, LeftToPay: rupees},
	}
}

// waiting is a bill whose statement isn't in: rupees is what was spent.
func waiting(card, statement string, rupees float64) *Bill {
	b := bill(card, statement, rupees)
	b.Cycle = fold.Cycle{Spent: rupees, LeftToPay: rupees}
	return b
}

// told is a bill fold calls paid; marked, one its owner does.
func told(card, statement string, rupees, left float64) *Bill {
	b := bill(card, statement, rupees)
	b.Cycle.Paid, b.Cycle.LeftToPay, b.Cycle.UpdatedAt = true, left, "2026-06-10T03:01:30Z"
	return b
}

// retired is a bill of a card no longer in use.
func retired(b *Bill) *Bill { b.CardInUse = false; return b }

func marked(card, statement string, rupees float64) *Bill {
	b := told(card, statement, rupees, rupees)
	b.Cycle.MarkedPaid = true
	return b
}

var serial int

// paid is a bank debit; linked, one fold linked to a card; refund, money back
// on a card; came, money back at the bank.
func paid(when string, rupees float64, narration string) move {
	serial++
	return move{uuid: fmt.Sprint("m", serial), at: at(when), paise: paise(rupees), bank: true, out: true, account: "bank", narration: narration}
}

func linked(when string, rupees float64, card string) move {
	m := paid(when, rupees, "UPI-SOME BANK BBPS-BILL ID 1")
	m.card = card
	return m
}

func refund(when string, rupees float64, card string) move {
	serial++
	return move{uuid: fmt.Sprint("m", serial), at: at(when), paise: paise(rupees), account: card}
}

func came(when string, rupees float64, narration string) move {
	m := paid(when, rupees, narration)
	m.out = false
	return m
}

// app is a payment through an app that says only whom it paid.
func app(when string, rupees float64, payee string) move {
	m := paid(when, rupees, "UPI-"+payee+"-PAY@BANK-BANK0000001-112233445599-PAY")
	m.to = payee
	return m
}

// other puts a move on another of one's bank accounts; named puts one's own
// name on it.
func other(m move) move { m.account = "bank 2"; return m }
func named(m move) move { m.named = true; return m }

const (
	gpay   = "UPI-GOOGLE INDIA DIGITAL-GPAY-CREDITCARD@BANK-BANK0000001-112233445566-UPI"
	masked = "UPI-GOOGLE INDIA DIGITAL-***********CARD@BANK-BANK0000001-112233445577-UPI"
	person = "UPI-ASHA R-ASHA@BANK-BANK0000001-112233445588-UPI"
	own    = "IMPS-112233445599-ASHA R-OTHER BANK-TO OWN"
)

// Each bill is judged afresh from the moves; want is the statuses, bill by bill.
func TestJudge(t *testing.T) {
	const may, june = "2026-05-22", "2026-06-22"
	bills := func(b ...*Bill) []*Bill { return b }
	moves := func(m ...move) []move { return m }
	want := func(s ...Status) []Status { return s }
	// often is n payments of as much to cards, a day apart from the statement on.
	often := func(n int, rupees float64) []move {
		var ms []move
		for d := range n {
			ms = append(ms, paid(time.Date(2026, 5, 24+d, 10, 0, 0, 0, ist).Format("2 Jan 15:04"), rupees, gpay))
		}
		return ms
	}
	for _, c := range []struct {
		name  string
		now   string
		bills []*Bill
		moves []move
		want  []Status
	}{
		{"a statement just in is due", "23 May 09:00", bills(bill("kestrel", may, 4268)), nil, want(Due)},
		{"a statement for nothing is settled", "23 May 09:00", bills(told("kestrel", may, 0, 0)), nil, want(Settled)},
		{"a card in credit owes nothing", "23 May 09:00", bills(bill("kestrel", may, -120)), nil, want(Settled)},

		{"the exact bill, from a UPI app", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 21:10", 4268, gpay)), want(Paid)},
		{"the app's handle masked", "6 Jun 09:00", bills(bill("kestrel", may, 18)), moves(paid("5 Jun 21:10", 18, masked)), want(Paid)},
		{"the bank's own card payment", "6 Jun 09:00", bills(bill("kestrel", may, 18)), moves(paid("5 Jun 21:10", 18, "CRD-PMNT-411111****1111")), want(Paid)},
		{"fold's name for it", "6 Jun 09:00", bills(bill("kestrel", may, 18)), moves(func() move { m := paid("5 Jun 21:10", 18, "BILLPAY 1"); m.to = "Kestrel Credit Card"; return m }()), want(Paid)},
		{"to a card, but not the bill", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 21:10", 4267, gpay)), want(Due)},
		{"short by some paise", "6 Jun 09:00", bills(bill("kestrel", may, 4268.5)), moves(paid("5 Jun 21:10", 4268, gpay)), want(Due)},
		{"spent on another card", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(func() move { m := paid("5 Jun 21:10", 4268, "SHOES"); m.bank = false; return m }()), want(Due)},

		{"a particular amount, to a payee nobody knows", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 21:10", 4268, "NEFT DR-SOME AGGREGATOR")), want(Paid)},
		{"a small one could be tea", "6 Jun 09:00", bills(bill("kestrel", may, 968)), moves(paid("5 Jun 21:10", 968, person)), want(Due)},
		{"a small one with paise", "6 Jun 09:00", bills(bill("kestrel", may, 968.4)), moves(paid("5 Jun 21:10", 968.4, person)), want(Paid)},
		{"a round one could be a friend", "6 Jun 09:00", bills(bill("kestrel", may, 5000)), moves(paid("5 Jun 21:10", 5000, person)), want(Due)},
		{"or a price", "6 Jun 09:00", bills(bill("kestrel", may, 1999)), moves(paid("5 Jun 21:10", 1999, "UPI-HERON SHOES-112233445511-UPI")), want(Due)},
		{"unless it went to a card", "6 Jun 09:00", bills(bill("kestrel", may, 1999)), moves(paid("5 Jun 21:10", 1999, gpay)), want(Paid)},
		{"or another bill", "6 Jun 09:00", bills(bill("kestrel", may, 500)), moves(paid("5 Jun 21:10", 500, "UPI-CITY POWER-POWER.BBPS@BANK-112233445566-CREDIT CARD")), want(Due)},

		{"before the statement: the last bill's", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("21 May 23:59", 4268, gpay)), want(Due)},
		{"on the statement's day: it may have counted", "6 Jun 09:00", bills(bill("kestrel", may, 310)), moves(linked("22 May 12:00", 20000, "kestrel")), want(Due)},
		{"the day after", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("23 May 00:10", 4268, gpay)), want(Paid)},

		{"what fold linked adds up", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(linked("2 Jun 10:00", 2268, "kestrel"), linked("5 Jun 10:00", 2000, "kestrel")), want(Paid)},
		{"and a little over", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(linked("2 Jun 10:00", 4300, "kestrel")), want(Paid)},
		{"or with a refund", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(linked("2 Jun 10:00", 4000, "kestrel"), refund("4 Jun 10:00", 268, "kestrel")), want(Paid)},
		{"the minimum is not the bill", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(linked("2 Jun 10:00", 200, "kestrel")), want(Due)},
		{"the minimum, then the rest from an app", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(linked("2 Jun 10:00", 200, "kestrel"), paid("5 Jun 10:00", 4068, gpay)), want(Paid)},
		{"the minimum, then all of it from an app", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(linked("2 Jun 10:00", 200, "kestrel"), paid("5 Jun 10:00", 4268, gpay)), want(Paid)},
		{"linked to another card", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(linked("5 Jun 10:00", 4268, "heron")), want(Due)},

		{"in two parts, from an app", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("2 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2268, masked)), want(Paid)},
		{"in three", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("25 May 10:00", 1000, gpay), paid("2 Jun 10:00", 1000, gpay), paid("5 Jun 10:00", 2268, masked)), want(Paid)},
		{"the first part so far", "3 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("2 Jun 10:00", 2000, gpay)), want(Due)},
		{"parts that come short", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("2 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2000, masked)), want(Due)},
		{"a part to someone who isn't a card", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("2 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2268, person)), want(Due)},
		{"a part from before the statement", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("21 May 10:00", 2000, gpay), paid("5 Jun 10:00", 2268, masked)), want(Due)},
		{"the minimum, then all of it in parts", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(linked("2 Jun 10:00", 200, "kestrel"), paid("3 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2268, masked)), want(Paid)},
		{"fold linked a part, the rest in parts", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(linked("2 Jun 10:00", 200, "kestrel"), paid("3 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2068, masked)), want(Paid)},
		{"a round rest, in round parts", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(linked("2 Jun 10:00", 268, "kestrel"), paid("3 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2000, masked)), want(Due)},
		{"in parts, through the card's own app", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(app("2 Jun 10:00", 2000, "KESTREL CARDS"), app("5 Jun 10:00", 2268, "Kestrel Cards Pvt")), want(Paid)},
		{"a round bill, paid again after it came back", "6 Jun 09:00", bills(bill("kestrel", may, 5000)),
			moves(paid("2 Jun 10:00", 5000, gpay), came("2 Jun 10:30", 5000, "REV-UPI-112233445566-UPI"), paid("5 Jun 10:00", 5000, masked)), want(Paid)},
		{"or before", "6 Jun 09:00", bills(bill("kestrel", may, 5000)),
			moves(paid("2 Jun 10:00", 5000, gpay), paid("2 Jun 10:05", 5000, masked), came("2 Jun 10:30", 5000, "REV-UPI-112233445566-UPI")), want(Paid)},
		{"a round bill, through its own app", "6 Jun 09:00", bills(bill("kestrel", may, 5000)), moves(app("5 Jun 10:00", 5000, "KESTREL")), want(Paid)},
		{"through another card's app", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(app("2 Jun 10:00", 2000, "HERON PAY"), app("5 Jun 10:00", 2268, "HERON PAY")), want(Due)},
		{"through an app whose name begins like the card's", "6 Jun 09:00", bills(bill("kite", may, 4268)), moves(app("2 Jun 10:00", 2000, "KITEWING PAY"), app("5 Jun 10:00", 2268, "KITEWING PAY")), want(Due)},
		{"a card with no name", "6 Jun 09:00", bills(func() *Bill { b := bill("kestrel", may, 4268); b.Name, b.Product = " card", ""; return b }()),
			moves(paid("2 Jun 10:00", 2000, person), paid("5 Jun 10:00", 2268, person)), want(Due)},
		{"in parts, less a refund that came after", "8 Jun 09:00", bills(bill("kestrel", may, 4268)),
			moves(paid("2 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2018, masked), refund("7 Jun 10:00", 250, "kestrel")), want(Due)},
		{"a shop with the name its owner gave the card", "6 Jun 09:00", bills(func() *Bill { b := bill("wren", may, 1499); b.Product = "Heron Bank Wren"; return b }()),
			moves(app("5 Jun 20:00", 1499, "WREN STORES")), want(Due)},
		{"through an app with a word of the card's name", "6 Jun 09:00", bills(bill("kestrel sky", may, 4268)), moves(app("2 Jun 10:00", 2000, "KESTREL CARDS"), app("5 Jun 10:00", 2268, "KESTREL CARDS")), want(Due)},
		{"the last part, of eight payments to cards", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(append(often(6, 150), paid("6 Jun 10:00", 2000, gpay), paid("7 Jun 10:00", 2268, masked))...), want(Paid)},
		{"of nine: too many to tell", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(append(often(7, 150), paid("6 Jun 10:00", 2000, gpay), paid("7 Jun 10:00", 2268, masked))...), want(Due)},
		{"of nine, one more than the bill", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(append(often(6, 150), paid("5 Jun 10:00", 5000.5, gpay), paid("6 Jun 10:00", 2000, gpay), paid("7 Jun 10:00", 2268, masked))...), want(Paid)},
		{"of nine, two another card's parts: too many to tell, look after look", "6 Jun 09:00", bills(bill("kestrel", may, 4268.35), bill("heron", "2026-05-25", 1500.7)),
			moves(append(often(5, 150), paid("2 Jun 10:00", 700, gpay), paid("3 Jun 10:00", 800.7, masked), paid("4 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2268.35, masked))...), want(Due, Paid)},
		{"a part fold linked to another card", "6 Jun 09:00", bills(bill("kestrel", may, 4268)),
			moves(func() move { m := paid("2 Jun 10:00", 2000, gpay); m.card = "heron"; return m }(), paid("5 Jun 10:00", 2268, masked)), want(Due)},
		{"the rest first, then a round part", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("2 Jun 10:00", 2268, gpay), paid("5 Jun 10:00", 2000, masked)), want(Due)},
		{"the rest first, and another card's round part", "4 Jun 09:00", bills(bill("kestrel", may, 9168.67), bill("heron", "2026-05-25", 12000.5)),
			moves(paid("2 Jun 10:00", 4168.67, gpay), paid("3 Jun 10:00", 5000, masked)), want(Due, Due)},
		{"and then that card's rest", "8 Jun 09:00", bills(bill("kestrel", may, 9168.67), bill("heron", "2026-05-25", 12000.5)),
			moves(paid("2 Jun 10:00", 4168.67, gpay), paid("3 Jun 10:00", 5000, masked), paid("7 Jun 10:00", 7000.5, masked)), want(Due, Paid)},
		{"the rest fold linked, then another card's round part", "4 Jun 09:00", bills(bill("kestrel", may, 9168.67), bill("heron", "2026-05-25", 12000.5)),
			moves(linked("2 Jun 10:00", 4168.67, "kestrel"), paid("3 Jun 10:00", 5000, masked)), want(Due, Due)},
		{"a round part and the rest the same minute", "3 Jun 09:00", bills(bill("kestrel", may, 9168.67)), moves(paid("2 Jun 10:00", 5000, gpay), paid("2 Jun 10:00", 4168.67, masked)), want(Due)},
		{"the rest and a round part the same minute", "3 Jun 09:00", bills(bill("kestrel", may, 9168.67)), moves(paid("2 Jun 10:00", 4168.67, masked), paid("2 Jun 10:00", 5000, gpay)), want(Due)},
		{"two particular parts, either way round", "6 Jun 09:00", bills(bill("kestrel", may, 9168.67)), moves(paid("2 Jun 10:00", 4718.17, gpay), paid("5 Jun 10:00", 4450.5, masked)), want(Paid)},
		{"a round part that failed, then another as much, and the rest", "6 Jun 09:00", bills(bill("kestrel", may, 9168.67)),
			moves(paid("1 Jun 10:00", 5000, gpay), came("1 Jun 10:30", 5000, "REV-UPI-112233445566-UPI"), paid("3 Jun 10:00", 5000, masked), paid("5 Jun 10:00", 4168.67, masked)), want(Due)},
		{"a particular part that failed, and paid again", "6 Jun 09:00", bills(bill("kestrel", may, 9168.67)),
			moves(paid("1 Jun 10:00", 5000, gpay), paid("3 Jun 10:00", 4168.67, gpay), came("3 Jun 10:30", 4168.67, "REV-UPI-112233445566-UPI"), paid("5 Jun 10:00", 4168.67, masked)), want(Paid)},
		{"a part that came back", "8 Jun 09:00", bills(bill("kestrel", may, 4268)),
			moves(paid("2 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2268, masked), came("7 Jun 10:00", 2000, "REV-UPI-112233445566-UPI")), want(Due)},

		{"with the paise rounded up", "6 Jun 09:00", bills(bill("kestrel", may, 4267.01)), moves(paid("5 Jun 10:00", 4268, gpay)), want(Paid)},
		{"a rupee over", "6 Jun 09:00", bills(bill("kestrel", may, 4267)), moves(paid("5 Jun 10:00", 4268, gpay)), want(Due)},
		{"the paise rounded up to a fifty", "6 Jun 09:00", bills(bill("kestrel", may, 4249.4)), moves(paid("5 Jun 10:00", 4250, gpay)), want(Paid)},
		{"or to what could be a price", "6 Jun 09:00", bills(bill("kestrel", may, 4998.65)), moves(paid("5 Jun 10:00", 4999, gpay)), want(Paid)},
		{"another card's bill paid rounded up to a round hundred, before this one's rest", "6 Jun 09:00", bills(bill("kestrel", may, 4268.35), bill("heron", "2026-05-25", 1499.78)),
			moves(paid("2 Jun 10:00", 1500, masked), paid("5 Jun 10:00", 2768.35, gpay)), want(Due, Due)},
		{"but not a rupee over", "6 Jun 09:00", bills(bill("kestrel", may, 4268.35), bill("heron", "2026-05-25", 1499)),
			moves(paid("2 Jun 10:00", 1500, masked), paid("5 Jun 10:00", 2768.35, gpay)), want(Paid, Due)},
		{"another card's bill as much, though fold linked some of it", "6 Jun 09:00", bills(bill("kestrel", may, 4268), bill("heron", "2026-05-25", 4268)),
			moves(linked("1 Jun 10:00", 200, "heron"), paid("5 Jun 10:00", 4268, gpay)), want(Due, Due)},
		{"a round payment a few paise over", "4 Jul 09:00", bills(bill("finch", "2026-07-01", 1499.78)), moves(paid("3 Jul 10:00", 1500, gpay)), want(Due)},
		{"some paise over, not rounded up", "4 Jul 09:00", bills(bill("finch", "2026-07-01", 169.21)), moves(paid("3 Jul 10:00", 169.61, gpay)), want(Due)},
		{"a few paise over the bill less a refund", "4 Jul 09:00", bills(bill("finch", "2026-07-01", 7234.4)),
			moves(refund("2 Jul 10:00", 2234.8, "finch"), paid("3 Jul 10:00", 5000, gpay)), want(Due)},
		{"a few paise over what fold's link left", "4 Jul 09:00", bills(bill("finch", "2026-07-01", 10499.5)),
			moves(linked("2 Jul 10:00", 500, "finch"), paid("3 Jul 10:00", 10000, gpay)), want(Due)},
		{"rounded up to the hundred: a part of another card's, perhaps", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4300, gpay)), want(Due)},
		{"in parts, the paise rounded up", "6 Jun 09:00", bills(bill("kestrel", may, 4267.6)), moves(paid("2 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2268, masked)), want(Paid)},
		{"in parts, rounded up to the hundred", "6 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("2 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2300, masked)), want(Due)},
		{"what fold linked, and the rest with the paise rounded up", "6 Jun 09:00", bills(bill("kestrel", may, 4268.35)), moves(linked("2 Jun 10:00", 200, "kestrel"), paid("5 Jun 10:00", 4069, gpay)), want(Paid)},
		{"less a refund, the paise rounded up", "6 Jun 09:00", bills(bill("kestrel", may, 20450.35)), moves(refund("25 May 10:00", 1250, "kestrel"), paid("5 Jun 10:00", 19201, gpay)), want(Paid)},
		{"what fold linked, a refund, and the rest with the paise rounded up", "6 Jun 09:00", bills(bill("kestrel", may, 20450.85)),
			moves(refund("25 May 10:00", 1250, "kestrel"), linked("1 Jun 10:00", 450.35, "kestrel"), paid("5 Jun 10:00", 18751, gpay)), want(Paid)},
		{"the paise rounded up, to a payee nobody knows", "6 Jun 09:00", bills(bill("kestrel", may, 4267.6)), moves(paid("5 Jun 10:00", 4268, "NEFT DR-SOME AGGREGATOR")), want(Due)},
		{"or to a person", "6 Jun 09:00", bills(bill("kestrel", may, 12505.53)), moves(paid("5 Jun 10:00", 12506, person)), want(Due)},

		{"parts that would pay another card's bill as well", "6 Jun 09:00", bills(bill("kestrel", may, 4268), bill("heron", "2026-05-25", 4268)),
			moves(paid("2 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2268, masked)), want(Due, Due)},
		{"or the paise rounded up, another card's", "6 Jun 09:00", bills(bill("kestrel", may, 4268), bill("heron", "2026-05-25", 4267.5)), moves(paid("5 Jun 10:00", 4268, gpay)), want(Due, Due)},
		{"what another card's bill asks for, less a refund", "6 Jun 09:00", bills(bill("kestrel", may, 4268), bill("heron", "2026-05-25", 4518)),
			moves(refund("27 May 10:00", 250, "heron"), paid("5 Jun 10:00", 4268, gpay)), want(Due, Due)},
		{"what fold's links left of another card's bill", "6 Jun 09:00", bills(bill("kestrel", may, 4068.35), bill("heron", "2026-05-25", 4268.35)),
			moves(linked("1 Jun 10:00", 200, "heron"), paid("5 Jun 10:00", 4068.35, gpay)), want(Due, Due)},
		{"another card's rest, paid before this one's statement", "11 Jun 09:00", bills(bill("heron", may, 4268.35), bill("kestrel", "2026-06-05", 4068.35)),
			moves(linked("1 Jun 10:00", 200, "heron"), paid("3 Jun 10:00", 4068.35, gpay), paid("10 Jun 10:00", 4068.35, masked)), want(Paid, Due)},
		{"a part a little over another card's bill", "6 Jun 09:00", bills(bill("kestrel", may, 4268), bill("heron", "2026-05-25", 1980)),
			moves(paid("2 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2268, masked)), want(Paid, Due)},
		{"another card's exact bill, a little over this one", "6 Jun 09:00", bills(bill("kestrel", may, 4268), bill("heron", "2026-05-25", 4300)),
			moves(paid("5 Jun 10:00", 4300, gpay)), want(Due, Paid)},
		{"a part that is another card's bill", "6 Jun 09:00", bills(bill("kestrel", may, 4268), bill("heron", "2026-05-25", 2000)),
			moves(paid("2 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2268, masked)), want(Due, Paid)},
		{"a part as much as another card's bill, paid", "6 Jun 09:00", bills(bill("kestrel", may, 14830), bill("heron", "2026-05-25", 10000)),
			moves(paid("2 Jun 10:00", 10000, gpay), paid("2 Jun 10:05", 10000, gpay), paid("5 Jun 10:00", 4830, masked)), want(Due, Paid)},
		{"two cards, each in parts", "6 Jun 09:00", bills(bill("kestrel", may, 14830), bill("heron", "2026-05-25", 27615.4)),
			moves(paid("2 Jun 10:00", 10000, gpay), paid("2 Jun 10:05", 20000, gpay), paid("5 Jun 10:00", 4830, masked), paid("5 Jun 10:05", 7615.4, masked)), want(Paid, Paid)},
		{"two cards in parts that pair up either way", "6 Jun 09:00", bills(bill("kestrel", may, 4932.5), bill("heron", "2026-05-25", 5268)),
			moves(paid("2 Jun 10:00", 2000, gpay), paid("2 Jun 10:05", 3000, gpay), paid("3 Jun 10:00", 2268, gpay), paid("5 Jun 10:00", 2932.5, masked)), want(Paid, Paid)},
		{"the other card paid in parts first", "6 Jun 09:00", bills(bill("kestrel", may, 6000), bill("heron", "2026-05-25", 9000)),
			moves(paid("27 May 10:00", 6000, gpay), paid("2 Jun 10:00", 3000, gpay)), want(Paid, Due)},
		{"another card's first part", "3 Jun 09:00", bills(bill("kestrel", may, 9843), bill("heron", "2026-05-25", 19713.45)),
			moves(paid("2 Jun 10:00", 10000, gpay)), want(Due, Due)},
		{"another card's parts, all of them", "6 Jun 09:00", bills(bill("kestrel", may, 23456.78), bill("heron", "2026-05-25", 31234.5)),
			moves(paid("2 Jun 10:00", 10000, gpay), paid("2 Jun 10:05", 10000, gpay), paid("3 Jun 10:00", 4000, gpay), paid("5 Jun 10:00", 7234.5, masked)), want(Due, Paid)},
		{"another card's parts, a little over, and a part of this one's", "4 Jun 09:00", bills(bill("kestrel", may, 9243.7), bill("heron", "2026-05-25", 4250.5)),
			moves(paid("2 Jun 10:00", 2000, gpay), paid("2 Jun 10:05", 2300, gpay), paid("3 Jun 10:00", 5000, gpay)), want(Due, Due)},
		{"another card of the same maker, through its app", "6 Jun 09:00", bills(bill("kestrel", may, 9843), bill("kestrel sky", "2026-05-25", 19713.45)),
			moves(app("2 Jun 10:00", 10000, "KESTREL CARDS")), want(Due, Due)},
		{"a hold let go, and a round first part", "3 Jun 09:00", bills(bill("kestrel", may, 14268)),
			moves(refund("25 May 10:00", 4500, "kestrel"), paid("2 Jun 10:00", 10000, gpay)), want(Due)},
		{"a part fold linked, then a hold let go", "5 Jun 09:00", bills(bill("kestrel", may, 14268)),
			moves(linked("2 Jun 10:00", 10000, "kestrel"), refund("4 Jun 10:00", 4500, "kestrel")), want(Due)},

		{"fold's word", "11 Jun 09:00", bills(told("kestrel", may, 4268, 0)), nil, want(Paid)},
		{"nothing left, but not called paid", "11 Jun 09:00", bills(func() *Bill { b := told("kestrel", may, 4268, 0); b.Cycle.Paid = false; return b }()), nil, want(Due)},
		{"called paid before its statement", "20 May 09:00", bills(func() *Bill { b := waiting("kestrel", may, 4268); b.Cycle.Paid = true; return b }()), nil, want(Upcoming)},
		{"called paid, though its statement never came", "27 May 09:00", bills(func() *Bill { b := waiting("kestrel", may, 4268); b.Cycle.Paid, b.Cycle.LeftToPay = true, 0; return b }()), nil, want(Unseen)},
		{"fold's word, for a payment the statement may have counted", "24 May 09:00", bills(told("kestrel", may, 310, 0)), moves(linked("22 May 12:00", 20000, "kestrel")), want(Due)},
		{"fold's word, when that payment was for the last bill", "24 May 09:00", bills(told("kestrel", may, 310, 0)), moves(linked("21 May 12:00", 20000, "kestrel")), want(Paid)},
		{"fold's word with something left", "11 Jun 09:00", bills(told("kestrel", may, 4268, 4068)), nil, want(Due)},
		{"fold's word, but it knows of only a part", "11 Jun 09:00", bills(told("kestrel", may, 4268, 0)), moves(linked("5 Jun 10:00", 200, "kestrel")), want(Due)},
		{"fold's word, and something else came back", "11 Jun 09:00", bills(told("kestrel", may, 4268, 0)), moves(paid("5 Jun 10:00", 90, person), came("7 Jun 10:00", 90, "REV-UPI-112233445588-UPI")), want(Paid)},
		{"fold's word, and something bought on the statement's day", "24 May 09:00", bills(told("kestrel", may, 310, 0)), moves(paid("22 May 12:00", 90, person)), want(Paid)},
		{"one's own word", "11 Jun 09:00", bills(marked("kestrel", may, 4268)), nil, want(Paid)},
		{"one's own word, the rest paid from a bank fold can't see", "11 Jun 09:00", bills(marked("kestrel", may, 4268)), moves(linked("5 Jun 10:00", 200, "kestrel")), want(Paid)},

		{"less a refund since the statement", "6 Jun 09:00", bills(bill("kestrel", may, 20450.35)), moves(refund("25 May 10:00", 1250, "kestrel"), paid("5 Jun 10:00", 19200.35, gpay)), want(Paid)},
		{"less the refunds that had counted by then", "6 Jun 09:00", bills(bill("kestrel", may, 36120.4)),
			moves(refund("25 May 10:00", 9400.15, "kestrel"), refund("4 Jun 10:00", 870, "kestrel"), paid("5 Jun 10:00", 26720.25, gpay)), want(Paid)},
		{"less both of them", "6 Jun 09:00", bills(bill("kestrel", may, 20450.35)),
			moves(refund("25 May 10:00", 1250, "kestrel"), refund("28 May 10:00", 300, "kestrel"), paid("5 Jun 10:00", 18900.35, gpay)), want(Paid)},
		{"less a refund the statement had counted", "6 Jun 09:00", bills(bill("kestrel", may, 20450.35)), moves(refund("20 May 10:00", 1250, "kestrel"), paid("5 Jun 10:00", 19200.35, gpay)), want(Due)},
		{"less a refund that came after", "11 Jun 09:00", bills(bill("kestrel", may, 20450.35)), moves(paid("5 Jun 10:00", 19200.35, gpay), refund("10 Jun 10:00", 1250, "kestrel")), want(Due)},
		{"another card's refund", "6 Jun 09:00", bills(bill("kestrel", may, 20450.35)), moves(refund("25 May 10:00", 1250, "heron"), paid("5 Jun 10:00", 19200.35, gpay)), want(Due)},
		{"a refund of it all, and some paise fold linked", "6 Jun 09:00", bills(bill("kestrel", may, 5180.65)), moves(refund("25 May 10:00", 5180.65, "kestrel"), linked("5 Jun 10:00", 0.5, "kestrel")), want(Due)},
		{"a refund of it all may be a hold let go", "6 Jun 09:00", bills(bill("kestrel", may, 5180.65)), moves(refund("25 May 10:00", 5180.65, "kestrel")), want(Due)},

		{"two cards asking for the same: whose is it?", "6 Jun 09:00", bills(bill("kestrel", may, 4268), bill("heron", "2026-05-25", 4268)),
			moves(paid("5 Jun 10:00", 4268, gpay), paid("5 Jun 10:05", 4268, gpay)), want(Due, Due)},
		{"paid before the other asked", "6 Jun 09:00", bills(bill("kestrel", may, 4268), bill("heron", "2026-05-25", 4268)), moves(paid("24 May 10:00", 4268, gpay)), want(Paid, Due)},
		{"the other's isn't in, but spent as much", "28 May 09:00", bills(bill("kestrel", may, 4268), waiting("heron", "2026-05-25", 4268)), moves(paid("27 May 10:00", 4268, gpay)), want(Due, Upcoming)},
		{"the other asked months ago", "6 Jun 09:00", bills(bill("heron", "2026-03-10", 4268), bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, gpay)), want(Due, Paid)},
		{"the same card asked for as much last month", "8 Jul 09:00", bills(bill("kestrel", may, 1180), bill("kestrel", june, 1180)),
			moves(paid("5 Jun 10:00", 1180, gpay), paid("7 Jul 10:00", 1180, gpay)), want(Paid, Paid)},

		{"unpaid when the next statement comes", "24 Jun 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 6468)), nil, want(Carried, Due)},
		{"paid late: the next statement's, not the last's", "24 Jun 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 6468)), moves(linked("23 Jun 10:00", 6468, "kestrel")), want(Carried, Paid)},
		{"paid late, on the next statement's day", "24 Jun 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 2200)), moves(linked("22 Jun 10:00", 4268, "kestrel")), want(Paid, Due)},
		{"two statements later", "24 Jul 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 6468), bill("kestrel", "2026-07-22", 7168)), moves(paid("5 Jul 10:00", 4268, gpay)), want(Carried, Carried, Due)},
		{"the next statement comes early, before the day to pay", "6 Jun 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", "2026-06-05", 4368)), nil, want(Due, Due)},
		{"and that day has passed, in India", "12 Jun 00:30", bills(bill("kestrel", may, 4268), bill("kestrel", "2026-06-05", 4368)), nil, want(Carried, Due)},

		{"a statement a few days out is on its way", "27 May 00:00", bills(waiting("kestrel", may, 4268)), nil, want(Upcoming)},
		{"a statement that never came", "27 May 09:00", bills(waiting("kestrel", may, 4268)), nil, want(Unseen)},
		{"a statement that never came, with nothing spent that fold saw", "27 May 09:00", bills(waiting("kestrel", may, 0)), nil, want(Unseen)},
		{"for a card no longer used", "27 May 09:00", bills(retired(waiting("kestrel", may, 0))), nil, want(Settled)},
		{"for one closed with something spent", "27 May 09:00", bills(retired(waiting("kestrel", may, 4268))), nil, want(Unseen)},
		{"a closed card's last statement", "27 May 09:00", bills(retired(bill("kestrel", may, 4268))), nil, want(Due)},
		{"no statement, and all that fold saw spent is paid", "6 Jun 09:00", bills(waiting("kestrel", may, 4268)), moves(linked("5 Jun 10:00", 4268, "kestrel")), want(Unseen)},
		{"from an app", "6 Jun 09:00", bills(waiting("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, gpay)), want(Unseen)},
		{"no statement, and marked as paid", "6 Jun 09:00", bills(func() *Bill { b := waiting("kestrel", may, 4268); b.Cycle.MarkedPaid = true; return b }()), nil, want(Paid)},
		{"and a payment fold linked to the card came back", "6 Jun 09:00", bills(func() *Bill { b := waiting("kestrel", may, 4268); b.Cycle.MarkedPaid = true; return b }()),
			moves(linked("2 Jun 10:00", 4268, "kestrel"), came("3 Jun 10:00", 4268, "BILLPAY REVERSAL")), want(Unseen)},
		{"two that never came: the newer speaks for both", "28 Jun 09:00", bills(waiting("kestrel", may, 4268), waiting("kestrel", june, 900)), nil, want(Carried, Unseen)},
		{"another card's doesn't", "28 Jun 09:00", bills(waiting("kestrel", may, 4268), bill("heron", june, 900)), nil, want(Unseen, Due)},
		{"and one that did come speaks for the one that didn't", "28 Jun 09:00", bills(waiting("kestrel", may, 4268), bill("kestrel", june, 900)), moves(paid("25 Jun 10:00", 900, gpay)), want(Carried, Paid)},

		{"a payment that came back", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, gpay), came("7 Jun 10:00", 4268, "REV-UPI-112233445566-UPI")), want(Due)},
		{"came back under another name", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, gpay), came("7 Jun 10:00", 4268, "BILLPAY REFUND 99")), want(Due)},
		{"only moved between one's own accounts", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, own), other(came("5 Jun 10:00", 4268, own))), want(Due)},
		{"with nothing to match them by but the amount", "8 Jun 09:00", bills(bill("kestrel", may, 4268)),
			moves(paid("5 Jun 10:00", 4268, "FUNDS TRANSFER DR-1"), other(came("5 Jun 12:00", 4268, "FUNDS TRANSFER CR-2"))), want(Due)},
		{"to one that fold can't see", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(named(paid("5 Jun 10:00", 4268, own))), want(Due)},
		{"and marked as paid", "8 Jun 09:00", bills(marked("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, own), other(came("5 Jun 10:00", 4268, own))), want(Paid)},
		{"from an app, under one's own name", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(named(paid("5 Jun 10:00", 4268, gpay))), want(Paid)},
		{"as much came into another account that day", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, gpay), other(came("5 Jun 12:00", 4268, person))), want(Paid)},
		{"as much came into another account days later", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, "NEFT DR-SOME AGGREGATOR"), other(came("7 Jun 10:00", 4268, person))), want(Paid)},
		{"as much came into the same account that day", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, "NEFT DR-SOME AGGREGATOR"), came("5 Jun 12:00", 4268, person)), want(Paid)},
		{"as much came back on a card that day", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, "NEFT DR-SOME AGGREGATOR"), refund("5 Jun 12:00", 4268, "heron")), want(Paid)},
		{"something else came into another account that day", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, "NEFT DR-SOME AGGREGATOR"), other(came("5 Jun 12:00", 90, person))), want(Paid)},
		{"linked to the card, and as much came into another account", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(named(linked("5 Jun 10:00", 4268, "kestrel")), other(came("5 Jun 12:00", 4268, person))), want(Paid)},
		{"and paid from there", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, own), other(came("5 Jun 10:00", 4268, own)), other(paid("5 Jun 10:09", 4268, gpay))), want(Paid)},
		{"failed, and paid again", "8 Jun 09:00", bills(bill("kestrel", may, 4268)),
			moves(paid("5 Jun 10:00", 4268, gpay), came("5 Jun 10:01", 4268, "REV-UPI-112233445566-UPI"), paid("5 Jun 10:05", 4268, masked)), want(Paid)},
		{"one return undoes one payment", "8 Jun 09:00", bills(bill("kestrel", may, 4268)),
			moves(paid("5 Jun 10:00", 4268, gpay), paid("5 Jun 10:05", 4268, masked), came("7 Jun 10:00", 4268, "REV-UPI-112233445566-UPI")), want(Paid)},
		{"paid twice, and both came back", "8 Jun 09:00", bills(bill("kestrel", may, 4268)),
			moves(paid("5 Jun 10:00", 4268, gpay), paid("5 Jun 10:05", 4268, masked), came("7 Jun 10:00", 4268, "REVERSAL 1"), came("7 Jun 10:01", 4268, "REVERSAL 2")), want(Due)},
		{"paid twice, one came back, and it doesn't say which", "8 Jun 09:00", bills(bill("kestrel", may, 4268)),
			moves(paid("5 Jun 10:00", 4268, gpay), paid("5 Jun 10:05", 4268, masked), came("7 Jun 10:00", 4268, "REVERSAL 1")), want(Due)},
		{"two cards' round parts, one came back, and it doesn't say which", "3 Jun 09:00", bills(bill("kestrel", may, 15234), bill("heron", "2026-05-25", 9843)),
			moves(paid("2 Jun 10:00", 10000, gpay), paid("2 Jun 10:20", 10000, masked), came("2 Jun 10:30", 10000, "BILLPAY REVERSAL"), paid("2 Jun 11:00", 5234, masked)), want(Due, Due)},
		{"paid twice, and the one that came back says which", "8 Jun 09:00", bills(bill("kestrel", may, 4268)),
			moves(paid("5 Jun 10:00", 4268, masked), paid("5 Jun 10:05", 4268, gpay), came("7 Jun 10:00", 4268, "REV-UPI-112233445566-UPI")), want(Paid)},
		{"a reversal of something weeks before", "20 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("25 May 10:00", 4268, gpay), came("19 Jun 10:00", 4268, "REVERSAL 1")), want(Paid)},
		{"as much from somebody else", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, gpay), came("7 Jun 10:00", 4268, "UPI-ASHA R-ASHA@BANK-BANK0000001-998877665544-RENT")), want(Paid)},
		{"something else came back", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, gpay), came("7 Jun 10:00", 90, "REVERSAL 1")), want(Paid)},
		{"a return to another account", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, gpay), other(came("7 Jun 10:00", 4268, "REVERSAL 1"))), want(Paid)},
		{"the card's own word that it came", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, gpay), func() move {
			m := refund("6 Jun 10:00", 4268, "kestrel")
			m.narration = "PAYMENT RECEIVED 112233445566"
			return m
		}()), want(Paid)},
		{"a return of something before it", "8 Jun 09:00", bills(bill("kestrel", may, 4268)), moves(came("4 Jun 10:00", 4268, "REVERSAL 1"), paid("5 Jun 10:00", 4268, gpay)), want(Paid)},
		{"fold's word about a payment that came back", "8 Jun 09:00", bills(told("kestrel", may, 4268, 0)), moves(linked("5 Jun 10:00", 4268, "kestrel"), came("7 Jun 10:00", 4268, "BILLPAY REVERSAL")), want(Due)},
		{"less a refund, and came back when the next statement had counted it", "25 Jun 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 2200)),
			moves(refund("25 May 10:00", 268, "kestrel"), paid("19 Jun 10:00", 4000, gpay), came("24 Jun 10:00", 4000, "REV-UPI-112233445566-UPI")), want(Due, Due)},
		{"one's own word, and a part came back", "8 Jun 09:00", bills(marked("kestrel", may, 4268)),
			moves(paid("2 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2268, masked), came("7 Jun 10:00", 2000, "REV-UPI-112233445566-UPI")), want(Due)},
		{"one's own word, and a payment of it came back", "8 Jun 09:00", bills(marked("kestrel", may, 4268)),
			moves(paid("5 Jun 10:00", 4268, "NEFT DR-SOME AGGREGATOR"), came("7 Jun 10:00", 4268, "REVERSAL 1")), want(Due)},
		{"one's own word, and a round payment of it came back", "8 Jun 09:00", bills(marked("kestrel", may, 5000)),
			moves(paid("5 Jun 10:00", 5000, "NEFT DR-SOME AGGREGATOR"), came("7 Jun 10:00", 5000, "REVERSAL 1")), want(Due)},
		{"one's own word, and a round hundred a few paise over it came back", "8 Jun 09:00", bills(marked("kestrel", may, 1499.78)),
			moves(paid("5 Jun 10:00", 1500, "NEFT DR-SOME AGGREGATOR"), came("7 Jun 10:00", 1500, "REVERSAL 1")), want(Due)},
		{"one's own word, and a payment of it with the paise rounded up came back", "8 Jun 09:00", bills(marked("kestrel", may, 4267.6)),
			moves(paid("5 Jun 10:00", 4268, "NEFT DR-SOME AGGREGATOR"), came("7 Jun 10:00", 4268, "REVERSAL 1")), want(Due)},
		{"one's own word, and a payment of it came back, another card's bill as much", "8 Jun 09:00", bills(marked("kestrel", may, 4268), bill("heron", "2026-05-25", 4268)),
			moves(paid("5 Jun 10:00", 4268, "NEFT DR-SOME AGGREGATOR"), came("7 Jun 10:00", 4268, "REVERSAL 1")), want(Due, Due)},
		{"one's own word, and the rest after fold's link came back", "8 Jun 09:00", bills(marked("kestrel", may, 4268)),
			moves(linked("1 Jun 10:00", 200, "kestrel"), paid("5 Jun 10:00", 4068, "NEFT DR-SOME AGGREGATOR"), came("7 Jun 10:00", 4068, "REVERSAL 1")), want(Due)},
		{"one's own word, and a payment to a card came back", "8 Jun 09:00", bills(marked("kestrel", may, 4268)),
			moves(paid("5 Jun 10:00", 4300, gpay), came("7 Jun 10:00", 4300, "REV-UPI-112233445566-UPI")), want(Due)},
		{"a payment to a card came back after the next statement, and nothing says it was this bill's", "25 Jun 09:00", bills(bill("kestrel", may, 4268.35), bill("kestrel", june, 6468.7)),
			moves(paid("21 Jun 10:00", 3000, gpay), came("23 Jun 10:00", 3000, "REV-UPI-112233445566-UPI")), want(Carried, Due)},
		{"a part came back when the next statement had counted it", "25 Jun 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 2200)),
			moves(paid("19 Jun 10:00", 2000, gpay), paid("20 Jun 10:00", 2268, masked), came("24 Jun 10:00", 2000, "REV-UPI-112233445566-UPI")), want(Due, Due)},
		{"the rest after fold's link came back when the next statement had counted it", "25 Jun 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 2200)),
			moves(linked("1 Jun 10:00", 200, "kestrel"), paid("19 Jun 10:00", 4068, gpay), came("24 Jun 10:00", 4068, "REV-UPI-112233445566-UPI")), want(Due, Due)},
		{"a part came back when the next statement had counted it, and that one was paid", "6 Jul 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 6468)),
			moves(paid("19 Jun 10:00", 2000, gpay), paid("20 Jun 10:00", 2268, masked), came("24 Jun 10:00", 2000, "REV-UPI-112233445566-UPI"), linked("5 Jul 10:00", 6468, "kestrel")), want(Due, Paid)},
		{"or a smaller one", "6 Jul 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 2200)),
			moves(paid("19 Jun 10:00", 2000, gpay), paid("20 Jun 10:00", 2268, masked), came("24 Jun 10:00", 2000, "REV-UPI-112233445566-UPI"), linked("5 Jul 10:00", 2200, "kestrel")), want(Due, Paid)},
		{"and the part paid again through the bill network", "6 Jul 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 6468)),
			moves(paid("19 Jun 10:00", 2000, gpay), paid("20 Jun 10:00", 2268, masked), came("24 Jun 10:00", 2000, "REV-UPI-112233445566-UPI"), linked("26 Jun 10:00", 2000, "kestrel"), linked("5 Jul 10:00", 6468, "kestrel")), want(Paid, Paid)},
		{"and the statement after asks for it", "25 Jul 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 6468), bill("kestrel", "2026-07-22", 3000)),
			moves(paid("19 Jun 10:00", 2000, gpay), paid("20 Jun 10:00", 2268, masked), came("24 Jun 10:00", 2000, "REV-UPI-112233445566-UPI"), linked("5 Jul 10:00", 6468, "kestrel")), want(Carried, Paid, Due)},
		{"the rest after fold's link came back when the next statement had counted it, and that one was paid", "6 Jul 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 6468)),
			moves(linked("1 Jun 10:00", 200, "kestrel"), paid("19 Jun 10:00", 4068, gpay), came("24 Jun 10:00", 4068, "REV-UPI-112233445566-UPI"), linked("5 Jul 10:00", 6468, "kestrel")), want(Due, Paid)},
		{"all of it came back when the next statement had counted it, and that one was paid", "6 Jul 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 6468)),
			moves(paid("19 Jun 10:00", 4268, gpay), came("24 Jun 10:00", 4268, "REV-UPI-112233445566-UPI"), linked("5 Jul 10:00", 6468, "kestrel")), want(Due, Paid)},
		{"the paise rounded up, and it came back after the next statement", "25 Jun 09:00", bills(bill("kestrel", may, 4267.6), bill("kestrel", june, 2200)),
			moves(paid("19 Jun 10:00", 4268, gpay), came("24 Jun 10:00", 4268, "REV-UPI-112233445566-UPI")), want(Due, Due)},
		{"and the next paid in full", "6 Jul 09:00", bills(bill("kestrel", may, 4268.35), bill("kestrel", june, 6468.7)),
			moves(paid("21 Jun 10:00", 3000, gpay), came("23 Jun 10:00", 3000, "REV-UPI-112233445566-UPI"), linked("5 Jul 10:00", 6468.7, "kestrel")), want(Carried, Paid)},
		{"one's own word, and a part came back and was paid again: as much may be another card's", "9 Jun 09:00", bills(marked("kestrel", may, 4268)),
			moves(paid("2 Jun 10:00", 2000, gpay), paid("5 Jun 10:00", 2268, masked), came("7 Jun 10:00", 2000, "REV-UPI-112233445566-UPI"), paid("8 Jun 10:00", 2000, gpay)), want(Due)},
		{"as it is: another card's first part", "8 Jun 09:00", bills(marked("kestrel", may, 4268), bill("heron", "2026-05-25", 9000.5)),
			moves(paid("2 Jun 10:00", 2000, gpay), paid("3 Jun 10:00", 2000, masked), paid("5 Jun 10:00", 2268, masked), came("7 Jun 10:00", 2000, "REV-UPI-112233445566-UPI")), want(Due, Due)},
		{"one's own word, and then it came back", "8 Jun 09:00", bills(marked("kestrel", may, 4268)), moves(paid("5 Jun 10:00", 4268, gpay), came("7 Jun 10:00", 4268, "REV-UPI-112233445566-UPI")), want(Due)},
		{"one's own word, and as much came back before the statement", "8 Jun 09:00", bills(marked("kestrel", may, 4268)), moves(paid("20 May 10:00", 4268, gpay), came("21 May 10:00", 4268, "REV-UPI-112233445566-UPI")), want(Paid)},
		{"one's own word, and another card's payment came back", "8 Jun 09:00", bills(marked("kestrel", may, 4268)), moves(func() move { m := paid("5 Jun 10:00", 4268, gpay); m.card = "heron"; return m }(), came("7 Jun 10:00", 4268, "REV-UPI-112233445566-UPI")), want(Paid)},
		{"came back when the next statement had counted it", "25 Jun 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 2200)),
			moves(paid("19 Jun 10:00", 4268, gpay), came("24 Jun 10:00", 4268, "REV-UPI-112233445566-UPI")), want(Due, Due)},
		{"and paid again", "28 Jun 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 2200)),
			moves(paid("19 Jun 10:00", 4268, gpay), came("24 Jun 10:00", 4268, "REV-UPI-112233445566-UPI"), paid("26 Jun 10:00", 4268, masked)), want(Paid, Due)},
		{"or in two parts", "28 Jun 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 6468)),
			moves(paid("19 Jun 10:00", 4268, gpay), came("24 Jun 10:00", 4268, "REV-UPI-112233445566-UPI"), paid("26 Jun 10:00", 2000, gpay), paid("27 Jun 10:00", 2268, masked)), want(Paid, Due)},
		{"both parts came back when the next statement had counted them, and all of it was paid again", "28 Jun 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 6468)),
			moves(paid("19 Jun 10:00", 2000, gpay), paid("20 Jun 10:00", 2268, masked), came("24 Jun 10:00", 2000, "REV-UPI-112233445566-UPI"), came("24 Jun 10:05", 2268, "REV-UPI-112233445577-UPI"), paid("26 Jun 10:00", 4268, gpay)), want(Paid, Due)},
		{"or that one paid by its link", "6 Jul 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 2200)),
			moves(paid("19 Jun 10:00", 2000, gpay), paid("20 Jun 10:00", 2268, masked), came("24 Jun 10:00", 2000, "REV-UPI-112233445566-UPI"), came("24 Jun 10:05", 2268, "REV-UPI-112233445577-UPI"), linked("5 Jul 10:00", 2200, "kestrel")), want(Due, Paid)},
		{"one part came back before the next statement, the other after: past it, all of it is more than was left", "28 Jun 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 6468)),
			moves(paid("19 Jun 10:00", 2000, gpay), paid("20 Jun 10:00", 2268, masked), came("21 Jun 10:00", 2268, "REV-UPI-112233445577-UPI"), came("24 Jun 10:00", 2000, "REV-UPI-112233445566-UPI"), paid("26 Jun 10:00", 4268, gpay)), want(Due, Due)},
		{"paid after the next statement, and that came back", "28 Jun 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 6468)),
			moves(linked("24 Jun 10:00", 4268, "kestrel"), came("26 Jun 10:00", 4268, "BILLPAY REVERSAL")), want(Carried, Due)},
		{"came back in time for the next statement", "25 Jun 09:00", bills(bill("kestrel", may, 4268), bill("kestrel", june, 6468)),
			moves(paid("19 Jun 10:00", 4268, gpay), came("20 Jun 10:00", 4268, "REV-UPI-112233445566-UPI")), want(Carried, Due)},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, b := range c.bills {
				b.DueDate = b.since().AddDate(0, 0, 19).Format(time.DateOnly)
			}
			for _, look := range []string{"first", "next"} { // nothing new, and nothing changes
				judge(c.bills, c.moves, at(c.now))
				var got []Status
				for _, b := range c.bills {
					got = append(got, b.Status)
					b.StatusAt = at(c.now)
				}
				if !slices.Equal(got, c.want) {
					t.Errorf("at the %s look: %v, want %v", look, got, c.want)
				}
			}
		})
	}
}

// A statement fold couldn't read the amount of is one that hasn't come: it
// isn't nothing to pay, and the last bill isn't part of it.
func TestJudge_AnUnreadStatement(t *testing.T) {
	last, unread := bill("kestrel", "2026-05-22", 4268), waiting("kestrel", "2026-06-22", 2200)
	unread.Cycle.StatementArrived = true
	for now, want := range map[string]Status{"24 Jun 09:00": Upcoming, "28 Jun 09:00": Unseen} {
		judge([]*Bill{last, unread}, nil, at(now))
		if last.Status != Due || unread.Status != want {
			t.Errorf("%s: %v, then %v; want due, then %v", now, last.Status, unread.Status, want)
		}
	}
}

// A bill says what paid it, when, and what is left.
func TestJudge_SaysWhatPaidIt(t *testing.T) {
	b := bill("kestrel", "2026-05-22", 4268)
	first, rest := linked("2 Jun 10:00", 200, "kestrel"), paid("5 Jun 23:50", 4068, gpay)
	judge([]*Bill{b}, []move{first}, at("3 Jun 09:00"))
	if b.Status != Due || b.Left() != 4068_00 || b.PaidOn != "" || len(b.Payments) != 1 {
		t.Errorf("in part: %v, left %d, paid on %q, %v", b.Status, b.Left(), b.PaidOn, b.Payments)
	}
	judge([]*Bill{b}, []move{first, rest}, at("6 Jun 09:00"))
	if b.Status != Paid || b.Left() != 0 || b.PaidOn != "2026-06-05" || len(b.Payments) != 2 {
		t.Errorf("in full: %v, left %d, paid on %q, %v", b.Status, b.Left(), b.PaidOn, b.Payments)
	}

	again := bill("kestrel", "2026-05-22", 4268)
	judge([]*Bill{again}, []move{paid("5 Jun 10:00", 4268, gpay), paid("6 Jun 10:00", 4268, masked), came("7 Jun 10:00", 4268, "REV-UPI-112233445566-UPI")}, at("8 Jun 09:00"))
	if again.PaidOn != "2026-06-06" {
		t.Errorf("the first came back, so it was paid on the 6th; got %q", again.PaidOn)
	}

	word := told("heron", "2026-05-22", 99, 0)
	word.StatusAt = at("10 Jun 09:00")
	for _, updated := range []string{"2026-06-09T19:30:00Z", "2026-06-12T03:00:00Z"} { // fold touches a cycle again later
		word.Cycle.UpdatedAt = updated
		judge([]*Bill{word}, nil, at("13 Jun 09:00"))
		if word.PaidOn != "2026-06-10" { // 1 am in India
			t.Errorf("by fold's word, paid on %q", word.PaidOn)
		}
	}
	for _, c := range []struct {
		name  string
		bill  func(*Bill)
		moves []move
		want  Status
		on    string
	}{
		{"then the payment shows", func(*Bill) {}, []move{paid("8 Jun 10:00", 99, gpay)}, Paid, "2026-06-08"},
		{"then fold takes it back", func(b *Bill) { b.Cycle.Paid = false }, nil, Due, ""},
		{"then it was for nothing", func(b *Bill) { b.Paise, b.Cycle.TotalDue = 0, 0 }, nil, Settled, ""},
	} {
		b := *word
		c.bill(&b)
		if judge([]*Bill{&b}, c.moves, at("14 Jun 09:00")); b.Status != c.want || b.PaidOn != c.on {
			t.Errorf("by fold's word, %s: %v on %q, want %v on %q", c.name, b.Status, b.PaidOn, c.want, c.on)
		}
	}

	short, most := bill("kestrel", "2026-05-22", 4268), linked("5 Jun 10:00", 4000, "kestrel")
	judge([]*Bill{short}, []move{most}, at("6 Jun 09:00"))
	if judge([]*Bill{short}, []move{most, refund("8 Jun 10:00", 268, "kestrel")}, at("9 Jun 09:00")); short.Status != Paid {
		t.Errorf("a refund made up the rest: %v", short.Status)
	}
}

// A bill paid in parts says so once the last part is in; a part alone takes
// nothing off it, as it could be another card's.
func TestJudge_PaidInParts(t *testing.T) {
	b := bill("kestrel", "2026-05-22", 4268)
	parts := []move{paid("1 Jun 10:00", 1000, gpay), paid("1 Jun 10:05", 1000, gpay), paid("2 Jun 10:00", 2000, gpay), paid("5 Jun 23:50", 2268, masked)}
	judge([]*Bill{b}, parts[:3], at("3 Jun 09:00"))
	if b.Status != Due || b.Left() != 4268_00 || len(b.Payments) != 0 {
		t.Errorf("before the last part: %v, left %d, %v", b.Status, b.Left(), b.Payments)
	}
	judge([]*Bill{b}, parts, at("6 Jun 09:00"))
	if b.Status != Paid || b.PaidOn != "2026-06-05" || len(b.Payments) != 2 || b.Payments[0].Paise != 2000_00 {
		t.Errorf("the fewest parts that pay it: %v on %q, %v", b.Status, b.PaidOn, b.Payments)
	}
	soon := bill("kestrel", "2026-05-22", 4268)
	judge([]*Bill{soon}, []move{paid("1 Jun 10:00", 2000, gpay), paid("2 Jun 10:00", 2268, gpay), paid("3 Jun 10:00", 2000, masked)}, at("6 Jun 09:00"))
	if soon.PaidOn != "2026-06-02" {
		t.Errorf("of as many parts, the soonest done: paid on %q", soon.PaidOn)
	}
	twice := bill("kestrel", "2026-05-22", 4268)
	judge([]*Bill{twice}, []move{paid("5 Jun 10:00", 4268, gpay), paid("6 Jun 10:00", 4268, masked)}, at("7 Jun 09:00"))
	if twice.PaidOn != "2026-06-05" || len(twice.Payments) != 1 {
		t.Errorf("paid twice, the first paid it: on %q, %v", twice.PaidOn, twice.Payments)
	}
	again := bill("kestrel", "2026-05-22", 4268)
	judge([]*Bill{again}, []move{paid("5 Jun 10:00", 4268, gpay), paid("6 Jun 10:00", 2000, masked), paid("7 Jun 10:00", 2268, masked)}, at("8 Jun 09:00"))
	if again.PaidOn != "2026-06-05" || len(again.Payments) != 1 {
		t.Errorf("paid twice, in parts the second time: on %q, %v", again.PaidOn, again.Payments)
	}

	up := bill("kestrel", "2026-05-22", 4267.6)
	judge([]*Bill{up}, []move{paid("5 Jun 10:00", 4268, gpay)}, at("6 Jun 09:00"))
	if up.Status != Paid || up.Left() != -40 {
		t.Errorf("the paise rounded up: %v, left %d", up.Status, up.Left())
	}
	up.StatusAt = at("6 Jun 09:00")
	if judge([]*Bill{up}, []move{paid("5 Jun 10:00", 4268, gpay)}, at("7 Jun 09:00")); up.Status != Paid || len(up.Payments) != 1 {
		t.Errorf("the paise rounded up, the next look: %v, %v", up.Status, up.Payments)
	}
}

// What one look leaves, the next builds on: another card's parts, or a
// payment made before its statement was in, never close this card's bill.
func TestJudge_LookByLook(t *testing.T) {
	type look struct {
		now  string
		seen int // of the moves
		want []Status
	}
	for name, c := range map[string]struct {
		bills []*Bill
		moves []move
		looks []look
		then  func([]*Bill) // between the first look and the second
	}{
		"another card paid in parts": {
			bills: []*Bill{bill("kestrel", "2026-05-22", 9843), bill("heron", "2026-05-25", 19713.45)},
			moves: []move{paid("2 Jun 10:00", 10000, gpay), paid("5 Jun 10:00", 9713.45, masked)},
			looks: []look{{"3 Jun 09:00", 1, []Status{Due, Due}}, {"6 Jun 09:00", 2, []Status{Due, Paid}}},
		},
		"paid a little over, before another card's statement was in": {
			bills: []*Bill{bill("kestrel", "2026-05-22", 4268), waiting("heron", "2026-05-25", 4100)},
			moves: []move{paid("26 May 10:00", 4300, gpay)},
			looks: []look{{"26 May 12:00", 1, []Status{Due, Upcoming}}, {"27 May 12:00", 1, []Status{Due, Due}}},
			then: func(bs []*Bill) {
				bs[1].Paise, bs[1].Cycle = 4250_50, fold.Cycle{StatementArrived: true, TotalDue: 4250.5, LeftToPay: 4250.5}
			},
		},
		"paid late, before the next statement was in": {
			bills: []*Bill{bill("kestrel", "2026-05-22", 1180), waiting("kestrel", "2026-06-22", 1180)},
			moves: []move{linked("24 Jun 10:00", 1180, "kestrel")},
			looks: []look{{"24 Jun 12:00", 1, []Status{Paid, Upcoming}}, {"26 Jun 12:00", 1, []Status{Paid, Due}}},
			then:  func(bs []*Bill) { bs[1].Cycle = fold.Cycle{StatementArrived: true, TotalDue: 1180, LeftToPay: 1180} },
		},
		"from an app": {
			bills: []*Bill{bill("kestrel", "2026-05-22", 1180), waiting("kestrel", "2026-06-22", 1180)},
			moves: []move{paid("24 Jun 10:00", 1180, gpay)},
			looks: []look{{"24 Jun 12:00", 1, []Status{Paid, Upcoming}}, {"26 Jun 12:00", 1, []Status{Paid, Due}}},
			then:  func(bs []*Bill) { bs[1].Cycle = fold.Cycle{StatementArrived: true, TotalDue: 1180, LeftToPay: 1180} },
		},
		"a part came back, and another card's as much was proven": {
			bills: []*Bill{marked("kestrel", "2026-05-22", 4268), bill("heron", "2026-05-28", 4500.5)},
			moves: []move{paid("26 May 10:00", 2000, gpay), paid("27 May 10:00", 2268, masked), paid("30 May 10:00", 2000, masked), paid("31 May 10:00", 2500.5, masked), came("1 Jun 10:00", 2000, "REV-UPI-112233445566-UPI")},
			looks: []look{{"2 Jun 09:00", 5, []Status{Due, Paid}}, {"2 Jun 09:15", 5, []Status{Due, Paid}}, {"2 Jun 09:30", 5, []Status{Due, Paid}}},
		},
		"a part came back, and the next statement was paid": {
			bills: []*Bill{bill("kestrel", "2026-05-22", 4268), bill("kestrel", "2026-06-22", 6468)},
			moves: []move{paid("19 Jun 10:00", 2000, gpay), paid("20 Jun 10:00", 2268, masked), came("24 Jun 10:00", 2000, "REV-UPI-112233445566-UPI"), linked("5 Jul 10:00", 6468, "kestrel")},
			looks: []look{{"25 Jun 09:00", 3, []Status{Due, Due}}, {"6 Jul 09:00", 4, []Status{Due, Paid}}, {"20 Jul 09:00", 4, []Status{Due, Paid}}},
		},
		"a part came back": {
			bills: []*Bill{bill("kestrel", "2026-05-22", 4268), bill("kestrel", "2026-06-22", 2200)},
			moves: []move{paid("19 Jun 10:00", 2000, gpay), paid("20 Jun 10:00", 2268, masked), came("24 Jun 10:00", 2000, "REV-UPI-112233445566-UPI")},
			looks: []look{{"21 Jun 09:00", 2, []Status{Paid, Due}}, {"25 Jun 09:00", 3, []Status{Due, Due}}, {"25 Jun 09:15", 3, []Status{Due, Due}}},
		},
	} {
		for _, b := range c.bills {
			b.DueDate = b.since().AddDate(0, 0, 19).Format(time.DateOnly)
		}
		for i, l := range c.looks {
			if i == 1 && c.then != nil {
				c.then(c.bills)
			}
			was := map[*Bill]Status{}
			for _, b := range c.bills {
				was[b] = b.Status
			}
			judge(c.bills, c.moves[:l.seen], at(l.now))
			var got []Status
			for _, b := range c.bills {
				if b.Status != was[b] { // as Sync keeps it
					b.StatusAt = at(l.now)
				}
				got = append(got, b.Status)
			}
			if !slices.Equal(got, l.want) {
				t.Errorf("%s, at %s: %v, want %v", name, l.now, got, l.want)
			}
		}
	}
}

// A closed bill stays closed, unless its payment comes back, or its statement
// asks for more than was thought, while it is watched.
func TestJudge_AVerdictStands(t *testing.T) {
	b, pay := bill("kestrel", "2026-05-22", 4268), paid("5 Jun 10:00", 4268, gpay)
	judge([]*Bill{b}, []move{pay}, at("6 Jun 09:00"))
	b.StatusAt = at("6 Jun 09:00")

	judge([]*Bill{b}, nil, at("7 Jun 09:00"))
	if b.Status != Paid {
		t.Error("fold lost sight of the payment, and the bill was owed again")
	}
	returned := came("9 Jun 10:00", 4268, "REV-UPI-112233445566-UPI")
	judge([]*Bill{b}, []move{pay, returned}, at("10 Jun 09:00"))
	if b.Status != Due || len(b.Payments) != 0 {
		t.Errorf("after the payment came back: %v %v", b.Status, b.Payments)
	}

	old := bill("kestrel", "2026-05-22", 4268)
	judge([]*Bill{old}, []move{pay}, at("6 Jun 09:00"))
	old.StatusAt = at("6 Jun 09:00")
	judge([]*Bill{old}, []move{pay, returned}, at("20 Jun 09:00"))
	if old.Status != Paid {
		t.Errorf("long closed: %v", old.Status)
	}

	more, all := bill("kestrel", "2026-05-22", 4268), linked("28 May 10:00", 4268, "kestrel")
	judge([]*Bill{more}, []move{all}, at("29 May 09:00"))
	more.StatusAt = at("29 May 09:00")
	more.Paise, more.Cycle.TotalDue = 4600_00, 4600
	judge([]*Bill{more}, []move{all}, at("30 May 09:00"))
	if more.Status != Due || more.Left() != 332_00 {
		t.Errorf("the statement asks for 332 more: %v, left %d", more.Status, more.Left())
	}

	less := bill("kestrel", "2026-05-22", 20450.35)
	moves := []move{refund("25 May 10:00", 1250, "kestrel"), paid("5 Jun 10:00", 19200.35, gpay)}
	judge([]*Bill{less}, moves, at("6 Jun 09:00"))
	less.StatusAt = at("6 Jun 09:00")
	judge([]*Bill{less}, append([]move{refund("24 May 10:00", 99.5, "kestrel")}, moves...), at("7 Jun 09:00"))
	if less.Status != Paid {
		t.Errorf("fold found an earlier refund, and the bill was %v again", less.Status)
	}
}

// Two bills never close with one payment, even where the refunds make both fit.
func TestJudge_OnePaymentOneBill(t *testing.T) {
	a, b := bill("kestrel", "2026-05-22", 5200.4), bill("heron", "2026-05-22", 5100.4)
	moves := []move{refund("25 May 10:00", 200, "kestrel"), refund("25 May 10:00", 100, "heron"), paid("5 Jun 10:00", 5000.4, gpay)}
	for _, look := range []string{"first", "next"} {
		judge([]*Bill{a, b}, moves, at("6 Jun 09:00"))
		if a.Status == Paid && b.Status == Paid {
			t.Errorf("at the %s look, one payment closed two bills", look)
		}
	}
}

// Nothing is read for a bill that nothing will change any more.
func TestFinal(t *testing.T) {
	for _, c := range []struct {
		status Status
		days   int // since it became that
		want   bool
	}{
		{Paid, 10, false}, {Paid, 11, true}, {Carried, 10, false}, {Carried, 11, true},
		{Due, 11, false}, {Unseen, 11, false}, {Settled, 11, false}, {Upcoming, 11, false},
	} {
		b := bill("kestrel", "2026-05-22", 4268)
		b.Status, b.StatusAt = c.status, at("23 May 09:00")
		if got := b.final(b.StatusAt.AddDate(0, 0, c.days)); got != c.want {
			t.Errorf("%s for %d days: %v", c.status, c.days, got)
		}
	}
}

// A bill so old that its card is no longer used is left as it is.
func TestJudge_GivesUp(t *testing.T) {
	late := bill("kestrel", "2026-05-22", 4268)
	judge([]*Bill{late}, nil, at("23 May 09:00"))
	judge([]*Bill{late}, []move{paid("2 Aug 10:00", 4268, gpay)}, at("3 Aug 09:00"))
	if late.Status != Paid {
		t.Errorf("paid after 71 days: %v", late.Status)
	}
	b := bill("kestrel", "2026-05-22", 4268)
	judge([]*Bill{b}, nil, at("23 May 09:00"))
	judge([]*Bill{b}, []move{paid("7 Aug 10:00", 4268, gpay)}, at("8 Aug 09:00"))
	if _, looking := oldest([]*Bill{b}, at("8 Aug 09:00")); b.Status != Due || looking {
		t.Errorf("after 77 days: %v, still looking: %v", b.Status, looking)
	}
}
