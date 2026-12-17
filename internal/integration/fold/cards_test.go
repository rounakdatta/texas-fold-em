package fold

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func clientFor(t *testing.T, path, body string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != path {
			t.Errorf("asked %s %s, want GET %s", r.Method, r.URL.Path, path)
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, func(context.Context) (AccessToken, error) {
		return AccessToken{AccessToken: "a", DeviceHash: "d", UserUUID: "u"}, nil
	}, srv.Client())
}

func TestListCards(t *testing.T) {
	cards, err := clientFor(t, "/v3/users/u/credit-cards", `{"data":{"accounts":[
		{"uuid":"c1","last_four_digits":"4321","credit_card":{"name":"Sky","provider":{"name":"Kestrel"}},
		 "cycle":{"uuid":"jun","statement_date":"2026-06-22","payment_due_date":null,"total_amount_due":0,"amount_spent_this_cycle":2310.446000000001,"calculated_payment_due":2310.45,"paid":false,"statement_arrived":false},
		 "previous_cycle":{"uuid":"may","statement_date":"2026-05-22","payment_due_date":"2026-06-11T00:00:00Z","total_amount_due":8245.37,"minimum_amount_due":410,"calculated_payment_due":0,"paid":true,"statement_arrived":true}},
		{"uuid":"c2","credit_card":{"name":"New","provider":{"name":"Heron"}},"cycle":null}]}}`).ListCards(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 2 || cards[0].ID != "c1" || cards[0].Name != "Kestrel Sky ****4321" || len(cards[0].Cycles) != 2 || len(cards[1].Cycles) != 0 {
		t.Fatalf("cards: %+v", cards)
	}
	may, jun := cards[0].Cycles[0], cards[0].Cycles[1]
	if may.UUID != "may" || !may.Paid || !may.StatementArrived || may.TotalDue != 8245.37 || may.MinimumDue != 410 || may.DueDate != "2026-06-11T00:00:00Z" || len(may.Raw) == 0 {
		t.Errorf("the last statement: %+v", may)
	}
	if jun.UUID != "jun" || jun.Paid || jun.StatementArrived || jun.DueDate != "" || jun.LeftToPay != 2310.45 {
		t.Errorf("the one running: %+v", jun)
	}
}

func TestBanksAsOf(t *testing.T) {
	for body, want := range map[string]string{
		`{"data":{"accounts":[{"track":"ACTIVELY","last_fetched_at":"2026-06-06T03:01:31.2Z"},{"track":"ACTIVELY","last_fetched_at":"2026-06-05T03:01:31Z"}]}}`: "2026-06-05T03:01:31Z",
		`{"data":{"accounts":[{"track":"ACTIVELY","last_fetched_at":"2026-06-06T03:01:31Z"},{"track":"PAUSED","last_fetched_at":"2026-01-05T03:01:31Z"}]}}`:     "2026-06-06T03:01:31Z",
		`{"data":{"accounts":[{"track":"ACTIVELY","last_fetched_at":null}]}}`:                                                                                   "0001-01-01T00:00:00Z",
		`{"data":{"accounts":[]}}`: "0001-01-01T00:00:00Z",
	} {
		if got, err := clientFor(t, "/v1/aa/data", body).BanksAsOf(t.Context()); err != nil || got.Format(time.RFC3339) != want {
			t.Errorf("%s: %v %v, want %s", body, got, err, want)
		}
	}
}
