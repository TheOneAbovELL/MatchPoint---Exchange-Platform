package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Trader is a registered user and their session.
type Trader struct {
	stack    *Stack
	Email    string
	Password string
	Token    string
	Account  string
	Cookie   *http.Cookie
}

// Register creates a new trader.
func (s *Stack) Register(t testing.TB) *Trader {
	t.Helper()
	trader := &Trader{stack: s, Email: "t-" + secret()[:12] + "@test.matchpoint.test", Password: "pw-" + secret()}
	response := s.Must(t, Request{Method: "POST", Path: "/api/v1/auth/register",
		Body: map[string]string{"email": trader.Email, "displayName": "Test Trader", "password": trader.Password}}, 201)
	trader.adopt(t, response)
	return trader
}

// Admin signs in as the bootstrap administrator.
func (s *Stack) Admin(t testing.TB) string {
	t.Helper()
	response := s.Must(t, Request{Method: "POST", Path: "/api/v1/auth/login",
		Body: map[string]string{"email": s.AdminEmail, "password": s.AdminPass}}, 200)
	var session struct {
		AccessToken string `json:"accessToken"`
	}
	if err := response.JSON(&session); err != nil {
		t.Fatal(err)
	}
	return session.AccessToken
}

func (tr *Trader) adopt(t testing.TB, response Response) {
	t.Helper()
	var session struct {
		AccessToken string `json:"accessToken"`
		User        struct {
			AccountID string `json:"accountId"`
		} `json:"user"`
	}
	if err := response.JSON(&session); err != nil {
		t.Fatal(err)
	}
	tr.Token, tr.Account = session.AccessToken, session.User.AccountID
	for _, c := range (&http.Response{Header: response.Header}).Cookies() {
		tr.Cookie = c
	}
}

// Must sends a request and fails the test unless the status matches.
func (s *Stack) Must(t testing.TB, r Request, want int) Response {
	t.Helper()
	response, err := s.Do(r)
	if err != nil {
		t.Fatalf("%s %s: %v", r.Method, r.Path, err)
	}
	if response.Status != want {
		t.Fatalf("%s %s: status %d, want %d: %s", r.Method, r.Path, response.Status, want, response.Body)
	}
	return response
}

// Get decodes a successful GET as the trader.
func (tr *Trader) Get(t testing.TB, path string, into any) {
	t.Helper()
	response := tr.stack.Must(t, Request{Method: "GET", Path: path, Token: tr.Token}, 200)
	if err := response.JSON(into); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

// Command is the engine's answer to an order or cancel.
type Command struct {
	Order     OrderView  `json:"order"`
	Fills     []FillView `json:"fills"`
	Duplicate bool       `json:"duplicate"`
	Sequence  uint64     `json:"sequence"`
}

// Order is the body of a new limit order.
func Order(instrument, side string, price, quantity int64) map[string]any {
	return map[string]any{"instrument": instrument, "side": side, "type": "LIMIT", "limitPrice": price, "quantity": quantity}
}

// Limit submits a limit order and expects it to be accepted.
func (tr *Trader) Limit(t testing.TB, instrument, side string, price, quantity int64) Command {
	t.Helper()
	response := tr.stack.Must(t, Request{Method: "POST", Path: "/api/v1/orders", Token: tr.Token,
		Body: Order(instrument, side, price, quantity)}, 201)
	var out Command
	if err := response.JSON(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// State is the trader's account as the engine sees it.
func (tr *Trader) State(t testing.TB) AccountView {
	t.Helper()
	var out AccountView
	tr.Get(t, "/api/v1/accounts/"+tr.Account, &out)
	return out
}

// Position returns one holding.
func Position(a AccountView, instrument string) PositionView {
	for _, p := range a.Positions {
		if p.Instrument == instrument {
			return p
		}
	}
	return PositionView{}
}

// Eventually retries until the condition holds.
func Eventually(t testing.TB, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("never happened: %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Reconciliation is the administrator's report.
type Reconciliation struct {
	Consistent         bool     `json:"consistent"`
	EngineSequence     uint64   `json:"engineSequence"`
	ProjectionSequence uint64   `json:"projectionSequence"`
	EngineViolations   []string `json:"engineViolations"`
	DatabaseViolations []string `json:"databaseViolations"`
}

// Reconcile waits for the projection to catch up, then checks engine and
// database invariants.
func (s *Stack) Reconcile(t testing.TB) Reconciliation {
	t.Helper()
	admin := s.Admin(t)
	var report Reconciliation
	Eventually(t, "projection catches up", func() bool {
		response, err := s.Do(Request{Method: "POST", Path: "/api/v1/admin/engine/reconcile", Token: admin})
		if err != nil || response.Status != 200 {
			return false
		}
		report = Reconciliation{}
		return response.JSON(&report) == nil && report.ProjectionSequence == report.EngineSequence
	})
	if !report.Consistent {
		t.Fatalf("reconciliation failed: engine=%v database=%v", report.EngineViolations, report.DatabaseViolations)
	}
	return report
}

// Message is a WebSocket envelope.
type Message struct {
	ID            string          `json:"id"`
	Type          string          `json:"type"`
	Sequence      uint64          `json:"sequence"`
	BookSequence  uint64          `json:"bookSequence"`
	SchemaVersion int             `json:"schemaVersion"`
	Instrument    string          `json:"instrument"`
	AccountID     string          `json:"accountId"`
	Payload       json.RawMessage `json:"payload"`
}

// Socket is a WebSocket client.
type Socket struct {
	conn     *websocket.Conn
	Messages chan Message
	closed   chan struct{}
}

// Socket connects and authenticates.
func (tr *Trader) Socket(t testing.TB) *Socket {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(tr.stack.APIURL, "http")+"/api/v1/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	conn.SetReadLimit(1 << 20)
	socket := &Socket{conn: conn, Messages: make(chan Message, 10_000), closed: make(chan struct{})}
	go func() {
		defer close(socket.closed)
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var m Message
			if json.Unmarshal(data, &m) == nil {
				socket.Messages <- m
			}
		}
	}()
	t.Cleanup(socket.Close)
	socket.Send(t, map[string]string{"op": "auth", "token": tr.Token})
	socket.State(t, "authenticated")
	return socket
}

// Send writes a client message.
func (s *Socket) Send(t testing.TB, message any) {
	t.Helper()
	data, _ := json.Marshal(message)
	if err := s.conn.Write(context.Background(), websocket.MessageText, data); err != nil {
		t.Fatal(err)
	}
}

// Next returns the next message of a type, skipping others.
func (s *Socket) Next(t testing.TB, kind string) Message {
	t.Helper()
	timeout := time.After(20 * time.Second)
	for {
		select {
		case m := <-s.Messages:
			if m.Type == kind {
				return m
			}
		case <-timeout:
			t.Fatalf("no %s message arrived", kind)
		case <-s.closed:
			if len(s.Messages) == 0 {
				t.Fatalf("socket closed while waiting for %s", kind)
			}
		}
	}
}

// State waits for a connection.status message with the given state.
func (s *Socket) State(t testing.TB, state string) map[string]any {
	t.Helper()
	for {
		m := s.Next(t, "connection.status")
		var payload map[string]any
		_ = json.Unmarshal(m.Payload, &payload)
		if fmt.Sprint(payload["state"]) == state {
			return payload
		}
	}
}

// Close ends the connection.
func (s *Socket) Close() { _ = s.conn.CloseNow() }
