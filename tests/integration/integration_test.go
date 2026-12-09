// Integration tests over the real request path: REST, gRPC, the engine's log,
// PostgreSQL projections, Redis and WebSockets.
package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	. "matchpoint/tests/harness"

	pb "matchpoint/gen/enginev1"
)

var stack *Stack

func TestMain(m *testing.M) { Run(m, &stack) }

func TestTradeFlowsFromRestToEngineToDatabase(t *testing.T) {
	seller, buyer := stack.Register(t), stack.Register(t)
	cash, units := seller.State(t).CashAvailable, Position(seller.State(t), "BETA").Available

	offer := seller.Limit(t, "BETA", "SELL", 25_100, 10)
	if offer.Order.Status != "ACCEPTED" || Position(seller.State(t), "BETA").Reserved != 10 {
		t.Fatalf("offer: %+v", offer.Order)
	}
	var book BookView
	buyer.Get(t, "/api/v1/instruments/BETA/orderbook", &book)
	if len(book.Asks) == 0 || book.Asks[0].Price != 25_100 || book.Asks[0].Quantity != 10 {
		t.Fatalf("book: %+v", book.Asks)
	}

	taken := buyer.Limit(t, "BETA", "BUY", 25_200, 4)
	if taken.Order.Status != "FILLED" || len(taken.Fills) != 1 || taken.Fills[0].Price != 25_100 {
		t.Fatalf("taken: %+v %+v", taken.Order, taken.Fills)
	}
	after := seller.State(t)
	if after.CashAvailable != cash+4*25_100 || Position(after, "BETA").Reserved != 6 || Position(after, "BETA").Available != units-10 {
		t.Fatalf("seller: %+v", after)
	}
	if b := buyer.State(t); b.CashAvailable != cash-4*25_100 || b.CashReserved != 0 || Position(b, "BETA").Available != units+4 {
		t.Fatalf("buyer: %+v", b)
	}
	report := stack.Reconcile(t)
	if report.EngineSequence < taken.Sequence {
		t.Fatalf("%+v", report)
	}

	// The projection now answers history queries.
	var trades struct {
		Items []struct {
			TradeID     int64  `json:"tradeId"`
			Side        string `json:"side"`
			Price       int64  `json:"price"`
			Quantity    int64  `json:"quantity"`
			RealizedPnl *int64 `json:"realizedPnl"`
		} `json:"items"`
		Meta struct {
			Source string `json:"source"`
		} `json:"meta"`
	}
	seller.Get(t, "/api/v1/trades", &trades)
	if len(trades.Items) != 1 || trades.Items[0].Side != "SELL" || trades.Items[0].RealizedPnl == nil ||
		*trades.Items[0].RealizedPnl != 4*(25_100-25_000) || trades.Meta.Source != "projection" {
		t.Fatalf("trades: %+v", trades)
	}
	var detail struct {
		Order OrderView  `json:"order"`
		Fills []FillView `json:"fills"`
		Meta  struct {
			Source string `json:"source"`
		} `json:"meta"`
	}
	seller.Get(t, fmt.Sprintf("/api/v1/orders/%d", offer.Order.OrderID), &detail)
	if detail.Meta.Source != "engine" || detail.Order.Status != "PARTIALLY_FILLED" || len(detail.Fills) != 1 {
		t.Fatalf("detail: %+v", detail)
	}
	var ledger struct {
		Items []struct {
			EntryType string `json:"entryType"`
			Asset     string `json:"asset"`
			Bucket    string `json:"bucket"`
			Amount    int64  `json:"amount"`
		} `json:"items"`
	}
	seller.Get(t, "/api/v1/accounts/"+seller.Account+"/ledger?limit=200", &ledger)
	totals := map[string]int64{}
	for _, e := range ledger.Items {
		totals[e.Asset+"/"+e.Bucket] += e.Amount
	}
	if totals["CASH/AVAILABLE"] != after.CashAvailable || totals["BETA/RESERVED"] != 6 ||
		totals["BETA/AVAILABLE"] != Position(after, "BETA").Available {
		t.Fatalf("ledger does not add up to the balances: %v", totals)
	}

	// Cancel releases the remainder and appears in the history.
	response := stack.Must(t, Request{Method: "POST", Path: fmt.Sprintf("/api/v1/orders/%d/cancel", offer.Order.OrderID), Token: seller.Token}, 200)
	var cancelled Command
	_ = response.JSON(&cancelled)
	if cancelled.Order.Status != "CANCELLED" || cancelled.Order.FilledQuantity != 4 || Position(seller.State(t), "BETA").Reserved != 0 {
		t.Fatalf("cancel: %+v", cancelled.Order)
	}
	again := stack.Must(t, Request{Method: "POST", Path: fmt.Sprintf("/api/v1/orders/%d/cancel", offer.Order.OrderID), Token: seller.Token}, 409)
	if again.Code() != "ORDER_NOT_CANCELLABLE" {
		t.Fatal(again.Code())
	}
	Eventually(t, "history shows the cancel", func() bool {
		var list struct {
			Items []OrderView `json:"items"`
		}
		seller.Get(t, "/api/v1/orders?status=CANCELLED", &list)
		return len(list.Items) == 1 && list.Items[0].OrderID == offer.Order.OrderID
	})
	var summary struct {
		RealizedPnl int64 `json:"realizedPnl"`
		OpenOrders  int   `json:"openOrders"`
	}
	seller.Get(t, "/api/v1/portfolio/summary", &summary)
	if summary.RealizedPnl != 400 || summary.OpenOrders != 0 {
		t.Fatalf("summary: %+v", summary)
	}
	var performance struct {
		Items []struct {
			Cumulative int64 `json:"cumulative"`
		} `json:"items"`
	}
	seller.Get(t, "/api/v1/portfolio/performance", &performance)
	if len(performance.Items) != 1 || performance.Items[0].Cumulative != 400 {
		t.Fatalf("performance: %+v", performance)
	}
	var positions struct {
		Items []PositionView `json:"items"`
	}
	seller.Get(t, "/api/v1/accounts/"+seller.Account+"/positions", &positions)
	if len(positions.Items) != 4 {
		t.Fatalf("positions: %+v", positions)
	}
}

func TestCrossAccountAccessIsRefused(t *testing.T) {
	alice, mallory := stack.Register(t), stack.Register(t)
	order := alice.Limit(t, "DELTA", "BUY", 100, 1)
	alice.Limit(t, "DELTA", "SELL", 90_000, 1)

	for _, path := range []string{
		"/api/v1/accounts/" + alice.Account,
		"/api/v1/accounts/" + alice.Account + "/balances",
		"/api/v1/accounts/" + alice.Account + "/ledger",
		"/api/v1/accounts/" + alice.Account + "/positions",
		fmt.Sprintf("/api/v1/orders/%d", order.Order.OrderID),
	} {
		response := stack.Must(t, Request{Method: "GET", Path: path, Token: mallory.Token}, 404)
		if strings.Contains(string(response.Body), alice.Account) {
			t.Fatalf("%s leaked the account", path)
		}
	}
	stack.Must(t, Request{Method: "POST", Path: "/api/v1/accounts/" + alice.Account + "/deposits",
		Token: mallory.Token, Body: map[string]int{"amount": 1}}, 404)
	cancel := stack.Must(t, Request{Method: "POST", Path: fmt.Sprintf("/api/v1/orders/%d/cancel", order.Order.OrderID), Token: mallory.Token}, 404)
	if cancel.Code() != "ORDER_NOT_FOUND" {
		t.Fatal(cancel.Code())
	}
	// There is no way to name an account when submitting: extra fields are refused.
	forged := Order("DELTA", "BUY", 100, 1)
	forged["accountId"] = alice.Account
	stack.Must(t, Request{Method: "POST", Path: "/api/v1/orders", Token: mallory.Token, Body: forged}, 400)

	var list struct {
		Items []OrderView `json:"items"`
	}
	mallory.Get(t, "/api/v1/orders?status=OPEN", &list)
	if len(list.Items) != 0 {
		t.Fatalf("mallory sees %d orders", len(list.Items))
	}
	for _, path := range []string{"/api/v1/admin/engine/status", "/api/v1/admin/engine/metrics", "/api/v1/admin/engine/recovery"} {
		stack.Must(t, Request{Method: "GET", Path: path, Token: mallory.Token}, 403)
		stack.Must(t, Request{Method: "GET", Path: path}, 401)
	}
	stack.Must(t, Request{Method: "POST", Path: "/api/v1/admin/instruments/ALPHA/status",
		Token: mallory.Token, Body: map[string]string{"status": "HALTED"}}, 403)

	// A WebSocket cannot subscribe to someone else's account.
	socket := mallory.Socket(t)
	socket.Send(t, map[string]string{"op": "subscribe", "channel": "account", "accountId": alice.Account})
	if got := socket.State(t, "error"); got["code"] != "FORBIDDEN" {
		t.Fatalf("%v", got)
	}
}

func TestSessionsRotateAndRevoke(t *testing.T) {
	user := stack.Register(t)
	if user.Cookie == nil || !user.Cookie.HttpOnly || user.Cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("refresh cookie: %+v", user.Cookie)
	}
	refresh := func(cookie *http.Cookie, headers map[string]string) (Response, error) {
		headers["Cookie"] = cookie.Name + "=" + cookie.Value
		return stack.Do(Request{Method: "POST", Path: "/api/v1/auth/refresh", Headers: headers})
	}
	csrf := func() map[string]string { return map[string]string{"X-Requested-With": "matchpoint"} }

	if r, _ := refresh(user.Cookie, map[string]string{}); r.Status != 403 {
		t.Fatalf("refresh without the header: %d", r.Status)
	}
	first, err := refresh(user.Cookie, csrf())
	if err != nil || first.Status != 200 {
		t.Fatalf("refresh: %v %d", err, first.Status)
	}
	rotated := (&http.Response{Header: first.Header}).Cookies()[0]
	if rotated.Value == user.Cookie.Value {
		t.Fatal("the refresh token was not rotated")
	}
	var session struct {
		AccessToken string `json:"accessToken"`
	}
	_ = first.JSON(&session)

	// Replaying the old token later means it was stolen: everything dies.
	time.Sleep(11 * time.Second) // beyond the two-tab grace period
	if r, _ := refresh(user.Cookie, csrf()); r.Status != 401 {
		t.Fatalf("reuse: %d", r.Status)
	}
	if r, _ := refresh(rotated, csrf()); r.Status != 401 {
		t.Fatalf("the family must be revoked: %d", r.Status)
	}
	stack.Must(t, Request{Method: "GET", Path: "/api/v1/auth/me", Token: session.AccessToken}, 401)
	stack.Must(t, Request{Method: "GET", Path: "/api/v1/auth/me", Token: user.Token}, 401)

	// Logout revokes the access token at once.
	other := stack.Register(t)
	stack.Must(t, Request{Method: "GET", Path: "/api/v1/auth/me", Token: other.Token}, 200)
	stack.Must(t, Request{Method: "POST", Path: "/api/v1/auth/logout", Token: other.Token, Headers: csrf()}, 204)
	stack.Must(t, Request{Method: "GET", Path: "/api/v1/auth/me", Token: other.Token}, 401)

	wrong := stack.Must(t, Request{Method: "POST", Path: "/api/v1/auth/login",
		Body: map[string]string{"email": other.Email, "password": "not-the-password"}}, 401)
	unknown := stack.Must(t, Request{Method: "POST", Path: "/api/v1/auth/login",
		Body: map[string]string{"email": "nobody@test.matchpoint.test", "password": "not-the-password"}}, 401)
	if wrong.Code() != unknown.Code() {
		t.Fatal("responses reveal which emails exist")
	}
	duplicate := stack.Must(t, Request{Method: "POST", Path: "/api/v1/auth/register",
		Body: map[string]string{"email": strings.ToUpper(other.Email), "displayName": "x", "password": "long-enough-password"}}, 409)
	if duplicate.Code() != "EMAIL_TAKEN" {
		t.Fatal(duplicate.Code())
	}
	stack.Must(t, Request{Method: "GET", Path: "/api/v1/auth/me", Token: "forged"}, 401)
}

func TestIdempotencyOverRest(t *testing.T) {
	trader := stack.Register(t)
	send := func(key string, quantity int64) Response {
		r, err := stack.Do(Request{Method: "POST", Path: "/api/v1/orders", Token: trader.Token, Key: key,
			Body: Order("ALPHA", "BUY", 5_000, quantity)})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// Twenty concurrent copies of one request create one order.
	var wg sync.WaitGroup
	results := make([]Response, 20)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = send("same-key", 3)
		}()
	}
	wg.Wait()
	ids := map[uint64]bool{}
	created := 0
	for _, r := range results {
		var c Command
		if err := r.JSON(&c); err != nil || (r.Status != 200 && r.Status != 201) {
			t.Fatalf("%d %s", r.Status, r.Body)
		}
		ids[c.Order.OrderID] = true
		if !c.Duplicate {
			created++
		}
	}
	if len(ids) != 1 || created != 1 {
		t.Fatalf("ids=%v created=%d", ids, created)
	}
	if state := trader.State(t); state.CashReserved != 15_000 {
		t.Fatalf("reserved %d, want one reservation of 15000", state.CashReserved)
	}
	if r := send("same-key", 4); r.Status != 409 || r.Code() != "DUPLICATE_REQUEST" {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	if r := send(strings.Repeat("k", 200), 1); r.Status != 400 {
		t.Fatalf("%d", r.Status)
	}
	deposit := func() Response {
		return stack.Must(t, Request{Method: "POST", Path: "/api/v1/accounts/" + trader.Account + "/deposits",
			Token: trader.Token, Key: "deposit-1", Body: map[string]int{"amount": 700}}, 200)
	}
	before := trader.State(t).CashAvailable
	deposit()
	deposit()
	if got := trader.State(t).CashAvailable; got != before+700 {
		t.Fatalf("credited %d", got-before)
	}
}

func TestValidationAndErrorShape(t *testing.T) {
	trader := stack.Register(t)
	post := func(body any, headers map[string]string) Response {
		r, err := stack.Do(Request{Method: "POST", Path: "/api/v1/orders", Token: trader.Token, Body: body, Headers: headers})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	cases := []struct {
		body   any
		status int
		code   string
	}{
		{Order("NOPE", "BUY", 100, 1), 404, "INSTRUMENT_NOT_FOUND"},
		{Order("ALPHA", "HOLD", 100, 1), 400, "INVALID_REQUEST"},
		{Order("ALPHA", "BUY", 100, 0), 422, "INVALID_ORDER"},
		{Order("ALPHA", "BUY", -100, 1), 422, "INVALID_ORDER"},
		{Order("BETA", "BUY", 25_001, 1), 422, "INVALID_ORDER"},
		{Order("ALPHA", "BUY", 100, 1_000_000), 422, "INVALID_ORDER"},
		{Order("ALPHA", "BUY", 10_000_000, 100), 422, "INSUFFICIENT_FUNDS"},
		{Order("ALPHA", "SELL", 100_000, 9_999), 422, "INSUFFICIENT_INVENTORY"},
		{[]byte(`{"instrument":"ALPHA","side":"BUY","type":"LIMIT","limitPrice":1.5,"quantity":1}`), 400, "INVALID_REQUEST"},
		{[]byte(`not json`), 400, "INVALID_REQUEST"},
		{[]byte(`{"instrument":"` + strings.Repeat("A", 20_000) + `"}`), 413, "PAYLOAD_TOO_LARGE"},
	}
	for i, c := range cases {
		r := post(c.body, nil)
		if r.Status != c.status || r.Code() != c.code {
			t.Errorf("case %d: %d %s, want %d %s", i, r.Status, r.Code(), c.status, c.code)
		}
		if !strings.Contains(string(r.Body), `"requestId"`) || strings.Contains(string(r.Body), "goroutine") {
			t.Errorf("case %d: %s", i, r.Body)
		}
	}
	if r := post(Order("ALPHA", "BUY", 100, 1), map[string]string{"Content-Type": "text/plain"}); r.Status != 415 {
		t.Errorf("content type: %d", r.Status)
	}
	if state := trader.State(t); state.CashReserved != 0 {
		t.Errorf("rejected orders changed balances: %+v", state)
	}
	Eventually(t, "rejected orders are recorded", func() bool {
		var list struct {
			Items []OrderView `json:"items"`
		}
		trader.Get(t, "/api/v1/orders?status=REJECTED&limit=100", &list)
		return len(list.Items) >= 6
	})
	for _, path := range []string{"/api/v1/orders?limit=1000", "/api/v1/orders?status=WRONG", "/api/v1/trades?scope=all",
		"/api/v1/trades?scope=market", "/api/v1/instruments/ALPHA/orderbook?depth=0"} {
		stack.Must(t, Request{Method: "GET", Path: path, Token: trader.Token}, 400)
	}
	stack.Must(t, Request{Method: "GET", Path: "/api/v1/nothing", Token: trader.Token}, 404)
	stack.Must(t, Request{Method: "DELETE", Path: "/api/v1/orders", Token: trader.Token}, 405)
	// SQL in parameters is data, not code.
	injected := stack.Must(t, Request{Method: "GET",
		Path: "/api/v1/orders?instrument=ALPHA%27%20OR%201%3D1%3B--", Token: trader.Token}, 200)
	if !strings.Contains(string(injected.Body), `"items":[]`) {
		t.Fatalf("%s", injected.Body)
	}
}

func TestPaginationWalksEveryOrderOnce(t *testing.T) {
	trader := stack.Register(t)
	want := map[uint64]bool{}
	for i := 0; i < 23; i++ {
		want[trader.Limit(t, "ALPHA", "BUY", 100, 1).Order.OrderID] = true
	}
	stack.Reconcile(t)
	for _, status := range []string{"", "OPEN"} {
		seen := map[uint64]bool{}
		cursor := ""
		pages := 0
		for {
			var page struct {
				Items      []OrderView `json:"items"`
				NextCursor string      `json:"nextCursor"`
			}
			path := "/api/v1/orders?limit=5&status=" + status
			if cursor != "" {
				path += "&before=" + cursor
			}
			trader.Get(t, path, &page)
			for _, o := range page.Items {
				if seen[o.OrderID] {
					t.Fatalf("order %d appears twice", o.OrderID)
				}
				seen[o.OrderID] = true
			}
			pages++
			if cursor = page.NextCursor; cursor == "" {
				break
			}
		}
		if len(seen) != len(want) || pages != 5 {
			t.Fatalf("status=%q: %d orders in %d pages", status, len(seen), pages)
		}
	}
}

func TestMarketDataAndPrivateEventsArriveOverWebSocket(t *testing.T) {
	maker, taker := stack.Register(t), stack.Register(t)
	watcher := taker.Socket(t)
	private := maker.Socket(t)
	private.Send(t, map[string]string{"op": "subscribe", "channel": "account"})
	private.State(t, "subscribed")
	watcher.Send(t, map[string]string{"op": "subscribe", "channel": "trades", "instrument": "GAMMA"})
	watcher.State(t, "subscribed")
	watcher.Send(t, map[string]string{"op": "subscribe", "channel": "orderbook", "instrument": "GAMMA"})
	snapshot := watcher.Next(t, "orderbook.snapshot")
	var book BookView
	if err := json.Unmarshal(snapshot.Payload, &book); err != nil || snapshot.SchemaVersion != 1 {
		t.Fatal(err)
	}

	offer := maker.Limit(t, "GAMMA", "SELL", 4_600, 5)
	delta := watcher.Next(t, "orderbook.delta")
	if delta.BookSequence != snapshot.BookSequence+1 || delta.ID == "" {
		t.Fatalf("delta %d after snapshot %d", delta.BookSequence, snapshot.BookSequence)
	}
	updated := private.Next(t, "order.updated")
	var order OrderView
	_ = json.Unmarshal(updated.Payload, &order)
	if order.OrderID != offer.Order.OrderID || order.Status != "ACCEPTED" {
		t.Fatalf("%+v", order)
	}

	taker.Limit(t, "GAMMA", "BUY", 4_600, 5)
	trade := watcher.Next(t, "trade.executed")
	if strings.Contains(string(trade.Payload), maker.Account) || strings.Contains(string(trade.Payload), "AccountId") {
		t.Fatalf("the public trade names a counterparty: %s", trade.Payload)
	}
	next := watcher.Next(t, "orderbook.delta")
	if next.BookSequence != delta.BookSequence+1 {
		t.Fatalf("gap: %d then %d", delta.BookSequence, next.BookSequence)
	}
	account := private.Next(t, "account.updated")
	for {
		var state AccountView
		_ = json.Unmarshal(account.Payload, &state)
		if Position(state, "GAMMA").Reserved == 0 && state.CashAvailable > 10_000_000 {
			break
		}
		account = private.Next(t, "account.updated")
	}
	// A client that was away asks again and gets the current book.
	watcher.Send(t, map[string]string{"op": "resync", "instrument": "GAMMA"})
	if got := watcher.Next(t, "orderbook.snapshot"); got.BookSequence != next.BookSequence {
		t.Fatalf("resync %d, last delta %d", got.BookSequence, next.BookSequence)
	}
}

func TestConcurrentTradingKeepsEveryInvariant(t *testing.T) {
	const traders, each = 12, 150
	group := make([]*Trader, traders)
	for i := range group {
		group[i] = stack.Register(t)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	outcomes := map[int]int{}
	for i, trader := range group {
		wg.Add(1)
		go func() {
			defer wg.Done()
			random := rand.New(rand.NewPCG(uint64(i), 99))
			var open []uint64
			for n := 0; n < each; n++ {
				if len(open) > 0 && random.IntN(4) == 0 {
					id := open[0]
					open = open[1:]
					r, err := stack.Do(Request{Method: "POST", Path: fmt.Sprintf("/api/v1/orders/%d/cancel", id), Token: trader.Token})
					if err != nil || (r.Status != 200 && r.Status != 409) {
						t.Errorf("cancel: %v %d %s", err, r.Status, r.Body)
						return
					}
					continue
				}
				side := []string{"BUY", "SELL"}[random.IntN(2)]
				body := Order("ALPHA", side, 10_000+int64(random.IntN(11)-5), 1+int64(random.IntN(8)))
				switch random.IntN(10) {
				case 0:
					body["timeInForce"] = "IOC"
				case 1:
					body["timeInForce"] = "FOK"
				case 2:
					body = map[string]any{"instrument": "ALPHA", "side": side, "type": "MARKET", "quantity": 3}
				}
				r, err := stack.Do(Request{Method: "POST", Path: "/api/v1/orders", Token: trader.Token, Body: body})
				if err != nil || (r.Status != 201 && r.Status != 422) {
					t.Errorf("order: %v %d %s", err, r.Status, r.Body)
					return
				}
				mu.Lock()
				outcomes[r.Status]++
				mu.Unlock()
				var c Command
				if r.Status == 201 && r.JSON(&c) == nil && c.Order.RemainingQuantity > 0 &&
					(c.Order.Status == "ACCEPTED" || c.Order.Status == "PARTIALLY_FILLED") {
					open = append(open, c.Order.OrderID)
				}
			}
		}()
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	report := stack.Reconcile(t)
	t.Logf("outcomes=%v events=%d", outcomes, report.EngineSequence)
}

func TestHaltingAnInstrument(t *testing.T) {
	trader := stack.Register(t)
	admin := stack.Admin(t)
	set := func(value string) {
		stack.Must(t, Request{Method: "POST", Path: "/api/v1/admin/instruments/DELTA/status",
			Token: admin, Body: map[string]string{"status": value}}, 200)
	}
	set("HALTED")
	r := stack.Must(t, Request{Method: "POST", Path: "/api/v1/orders", Token: trader.Token, Body: Order("DELTA", "BUY", 100, 1)}, 422)
	if r.Code() != "INSTRUMENT_HALTED" {
		t.Fatal(r.Code())
	}
	set("ACTIVE")
	trader.Limit(t, "DELTA", "BUY", 100, 1)
}

func TestOperationalEndpoints(t *testing.T) {
	ready := stack.Must(t, Request{Method: "GET", Path: "/readyz"}, 200)
	if !strings.Contains(string(ready.Body), `"engine":"ok"`) || !strings.Contains(string(ready.Body), `"redis":"ok"`) {
		t.Fatalf("%s", ready.Body)
	}
	admin := stack.Admin(t)
	for _, path := range []string{"/api/v1/admin/engine/status", "/api/v1/admin/engine/metrics", "/api/v1/admin/engine/recovery"} {
		stack.Must(t, Request{Method: "GET", Path: path, Token: admin}, 200)
	}
	stack.Must(t, Request{Method: "POST", Path: "/api/v1/admin/engine/snapshot", Token: admin}, 200)
	spec := stack.Must(t, Request{Method: "GET", Path: "/api/openapi.json"}, 200)
	if !strings.Contains(string(spec.Body), `"/api/v1/orders/{orderId}/cancel"`) {
		t.Fatal("the OpenAPI document is incomplete")
	}
	stack.Must(t, Request{Method: "GET", Path: "/swagger"}, 200)
	stack.Must(t, Request{Method: "GET", Path: "/swagger/docs.js"}, 200)

	response, err := http.Get(stack.MetricsURL())
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	for _, name := range []string{"mp_engine_up 1", "mp_engine_trades_total", "mp_engine_sequence", "mp_projection_lag_events",
		"mp_ws_connections", "mp_http_requests_total", "mp_engine_rpc_duration_seconds", "mp_engine_recovery_duration_seconds"} {
		if !strings.Contains(string(body), name) {
			t.Errorf("metrics lack %s", name)
		}
	}
	// Logs carry correlation ids and never secrets.
	logs := stack.Logs("api", 2_000) + stack.Logs("engine", 2_000)
	if !strings.Contains(logs, `"request_id"`) {
		t.Error("no correlation ids in the logs")
	}
	for _, forbidden := range []string{stack.AdminPass, stack.Token, "Bearer "} {
		if strings.Contains(logs, forbidden) {
			t.Error("a secret was logged")
		}
	}
}

func TestEngineRejectsCallersWithoutTheToken(t *testing.T) {
	client, _, done, err := stack.Engine()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = client.GetEngineStatus(ctx, &pb.EngineStatusRequest{})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("no token: %v", err)
	}
	_, err = client.SubmitOrder(ctx, &pb.SubmitOrderRequest{AccountId: "x", IdempotencyKey: "k"})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("no token: %v", err)
	}
}

func TestEngineValidatesInternalCommandsItself(t *testing.T) {
	client, ctx, done, err := stack.Engine()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	for name, request := range map[string]*pb.SubmitOrderRequest{
		"system account":  {AccountId: "SYSTEM", IdempotencyKey: "k"},
		"no key":          {AccountId: "someone"},
		"hostile id":      {AccountId: "a'; DROP TABLE orders;--", IdempotencyKey: "k"},
		"unknown account": {AccountId: "someone", IdempotencyKey: "k"},
	} {
		_, err := client.SubmitOrder(ctx, request)
		if code := status.Code(err); code != codes.InvalidArgument && code != codes.NotFound {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRateLimiting(t *testing.T) {
	stack.StopAPI()
	// The counters live in Redis and survive an API restart; start them afresh.
	stack.KillRedis()
	if err := stack.StartRedis(); err != nil {
		t.Fatal(err)
	}
	stack.APIEnv = []string{"RATE_LIMIT_AUTH_PER_MINUTE=3", "RATE_LIMIT_ORDERS_PER_MINUTE=1000000", "RATE_LIMIT_API_PER_MINUTE=1000000"}
	if err := stack.StartAPI(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stack.StopAPI()
		stack.APIEnv = nil
		if err := stack.StartAPI(); err != nil {
			t.Fatal(err)
		}
	}()
	codes := []int{}
	for i := 0; i < 6; i++ {
		r, err := stack.Do(Request{Method: "POST", Path: "/api/v1/auth/login",
			// A forwarded address from an untrusted peer must not reset the budget.
			Headers: map[string]string{"X-Real-IP": fmt.Sprintf("10.0.0.%d", i)},
			Body:    map[string]string{"email": "nobody@test.matchpoint.test", "password": "wrong-password"}})
		if err != nil {
			t.Fatal(err)
		}
		codes = append(codes, r.Status)
		if r.Status == 429 && (r.Code() != "RATE_LIMIT_EXCEEDED" || r.Header.Get("Retry-After") == "") {
			t.Fatalf("%s", r.Body)
		}
	}
	if fmt.Sprint(codes) != "[401 401 401 429 429 429]" {
		t.Fatalf("statuses %v", codes)
	}
}
