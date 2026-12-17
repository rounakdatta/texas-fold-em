package ui

import (
	"net/http"
	"testing"
	"time"
)

func TestBills(t *testing.T) {
	rh := newReviewHarness(t)
	var none map[string]any
	if code := rh.getJSON(t, "/api/bills", &none); code != http.StatusOK || none["as_of"] != nil || len(none["bills"].([]any)) != 0 {
		t.Fatalf("before the first look: %d %v", code, none)
	}

	day := func(n int) string { return time.Now().AddDate(0, 0, n).Format(time.DateOnly) }
	add := func(id, statement, due, status, paidOn, payments string, paise int64) {
		t.Helper()
		mustExec(t, rh.db, `INSERT INTO bills (cycle_uuid, card_id, name, statement_date, due_date, amount_paise, minimum_paise, status, status_at, paid_on, payments, raw_payload)
			VALUES (?, 'c', 'Kestrel Sky card', ?, ?, ?, 20000, ?, '2026-05-23T09:00:00Z', ?, ?, '{}')`, id, statement, due, paise, status, paidOn, payments)
	}
	pay := `[{"uuid":"t1","on":"2026-06-05","paise":20000,"to":"KESTREL BANK"}]`
	add("ancient", "2020-01-01", "2020-01-20", "paid", "2020-01-19", pay, 20000)
	add("forgotten", "2020-02-01", "2020-02-20", "due", "", "[]", 100)
	add("paid", day(-60), day(-40), "paid", day(-41), pay, 20000)
	add("word", day(-59), day(-39), "paid", day(-41), "[]", 20000)
	add("part", day(-30), day(-10), "due", "", pay, 123450_75)
	add("missing", day(-20), "", "unseen", "", "[]", 5000)
	add("next", day(5), "", "upcoming", "", "[]", 7000)
	mustExec(t, rh.db, `INSERT INTO bill_checks (id, checked_at, banks_as_of) VALUES (1, '2026-06-06T03:15:00Z', '2026-06-06T03:01:31Z')`)

	var got billsResponse
	rh.getJSON(t, "/api/bills", &got)
	if got.AsOf.Format(time.RFC3339) != "2026-06-06T03:15:00Z" || got.PaymentsAsOf.Format(time.RFC3339) != "2026-06-06T03:01:31Z" {
		t.Errorf("as of %v, payments as of %v", got.AsOf, got.PaymentsAsOf)
	}
	want := []struct {
		id           string
		amount, left float64
		note         string
	}{
		{"forgotten", 1, 1, ""}, // open, however old
		{"paid", 200, 0, "₹200 to Kestrel Bank"},
		{"word", 200, 0, "fold has it as paid"},
		{"part", 123450.75, 123250.75, "Paid so far: ₹200 to Kestrel Bank"},
		{"missing", 50, 50, "Its statement hasn't reached fold"},
		{"next", 70, 70, ""},
	}
	if len(got.Bills) != len(want) {
		t.Fatalf("%d bills, want %d: %+v", len(got.Bills), len(want), got.Bills)
	}
	for i, w := range want {
		if b := got.Bills[i]; b.ID != w.id || b.Amount != w.amount || b.Left != w.left || b.Note != w.note || b.Currency != "INR" || b.Name != "Kestrel Sky card" {
			t.Errorf("bill %d = %+v, want %+v", i, b, w)
		}
	}
}
