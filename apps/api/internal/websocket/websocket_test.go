package websocket

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	ws "github.com/coder/websocket"

	"matchpoint/apps/api/internal/httpx"
	"matchpoint/apps/api/internal/views"
	pb "matchpoint/gen/enginev1"
)

func testServer(t *testing.T, change func(*Server)) (*Server, string) {
	t.Helper()
	limits := DefaultLimits()
	limits.Heartbeat = 50 * time.Millisecond
	limits.AuthTimeout = 300 * time.Millisecond
	s := &Server{
		Hub: NewHub(), Limits: limits,
		Authenticate: func(_ context.Context, token string) (httpx.Principal, time.Time, error) {
			user, ok := strings.CutPrefix(token, "valid-")
			if !ok {
				return httpx.Principal{}, time.Time{}, httpx.ErrUnauthenticated
			}
			return httpx.Principal{UserID: user, AccountID: "account-" + user, SessionID: "s"}, time.Now().Add(time.Hour), nil
		},
		SessionActive: func(context.Context, string) (bool, error) { return true, nil },
		Snapshot: func(_ context.Context, instrument string) (views.OrderBook, error) {
			if instrument != "ALPHA" {
				return views.OrderBook{}, httpx.ErrInstrumentNotFound
			}
			return views.OrderBook{Instrument: instrument, BookSequence: 7, EngineSequence: 70}, nil
		},
	}
	if change != nil {
		change(s)
	}
	web := httptest.NewServer(s)
	t.Cleanup(web.Close)
	return s, "ws" + strings.TrimPrefix(web.URL, "http")
}

type peer struct {
	t    *testing.T
	conn *ws.Conn
}

func dial(t *testing.T, url, token string) *peer {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := ws.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	p := &peer{t, conn}
	if token != "" {
		p.send(map[string]string{"op": "auth", "token": token})
		p.expectState("authenticated")
	}
	return p
}

func (p *peer) send(v any) {
	p.t.Helper()
	data, _ := json.Marshal(v)
	if err := p.conn.Write(context.Background(), ws.MessageText, data); err != nil {
		p.t.Fatal(err)
	}
}

func (p *peer) read() (Message, map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, data, err := p.conn.Read(ctx)
	if err != nil {
		return Message{}, nil, err
	}
	var m Message
	if err := json.Unmarshal(data, &m); err != nil {
		p.t.Fatal(err)
	}
	payload, _ := m.Payload.(map[string]any)
	return m, payload, nil
}

func (p *peer) next(kind string) (Message, map[string]any) {
	p.t.Helper()
	for {
		m, payload, err := p.read()
		if err != nil {
			p.t.Fatalf("waiting for %s: %v", kind, err)
		}
		if m.Type == kind {
			return m, payload
		}
	}
}

func (p *peer) expectState(state string) map[string]any {
	p.t.Helper()
	for {
		_, payload := p.next("connection.status")
		if payload["state"] == state {
			return payload
		}
	}
}

func (p *peer) expectClose(code ws.StatusCode) {
	p.t.Helper()
	for {
		_, _, err := p.read()
		if err == nil {
			continue
		}
		var closed ws.CloseError
		if !errors.As(err, &closed) || closed.Code != code {
			p.t.Fatalf("want close %d, got %v", code, err)
		}
		return
	}
}

func TestAuthenticationIsRequiredFirst(t *testing.T) {
	_, url := testServer(t, nil)

	p := dial(t, url, "")
	p.send(map[string]string{"op": "subscribe", "channel": "orderbook", "instrument": "ALPHA"})
	p.expectClose(4001)

	p = dial(t, url, "")
	p.send(map[string]string{"op": "auth", "token": "forged"})
	p.expectClose(4001)

	p = dial(t, url, "") // says nothing at all
	if _, _, err := p.read(); err == nil {
		t.Fatal("a silent client must be disconnected")
	}
}

func TestCannotSubscribeToAnotherAccount(t *testing.T) {
	s, url := testServer(t, nil)
	p := dial(t, url, "valid-alice")
	p.send(map[string]string{"op": "subscribe", "channel": "account", "accountId": "account-bob"})
	if got := p.expectState("error"); got["code"] != "FORBIDDEN" {
		t.Fatalf("%v", got)
	}
	// Bob's events must not reach Alice, even after the refused attempt.
	p.send(map[string]string{"op": "subscribe", "channel": "account"})
	p.expectState("subscribed")
	s.Hub.AccountState = func(_ context.Context, id string) (views.Account, error) { return views.Account{AccountID: id}, nil }
	order := func(id uint64, account string) *pb.Event {
		return &pb.Event{Sequence: id, Body: &pb.Event_OrderAccepted{OrderAccepted: &pb.OrderAccepted{
			Order: &pb.Order{OrderId: id, AccountId: account}}}}
	}
	s.Hub.PublishPrivate(context.Background(), []*pb.EventBatch{{Events: []*pb.Event{order(1, "account-bob"), order(2, "account-alice")}}})
	m, payload := p.next("order.updated")
	if m.AccountID != "account-alice" || payload["orderId"] != float64(2) {
		t.Fatalf("%+v %v", m, payload)
	}
}

func TestSnapshotThenOnlySubscribedDeltas(t *testing.T) {
	s, url := testServer(t, nil)
	p := dial(t, url, "valid-alice")
	p.send(map[string]string{"op": "subscribe", "channel": "orderbook", "instrument": "ALPHA"})
	m, _ := p.next("orderbook.snapshot")
	if m.BookSequence != 7 || m.SchemaVersion != 1 || m.ID == "" || m.Instrument != "ALPHA" {
		t.Fatalf("%+v", m)
	}
	delta := func(instrument string, sequence uint64) *pb.EventBatch {
		return &pb.EventBatch{Events: []*pb.Event{{Sequence: 71}},
			BookDeltas: []*pb.BookDelta{{Instrument: instrument, BookSequence: sequence}}}
	}
	s.Hub.PublishMarket(delta("BETA", 3))
	s.Hub.PublishMarket(delta("ALPHA", 8))
	m, _ = p.next("orderbook.delta")
	if m.Instrument != "ALPHA" || m.BookSequence != 8 || m.Sequence != 71 {
		t.Fatalf("%+v", m)
	}
	p.send(map[string]string{"op": "resync", "instrument": "ALPHA"})
	p.next("orderbook.snapshot")
	p.send(map[string]string{"op": "subscribe", "channel": "orderbook", "instrument": "NOPE"})
	if got := p.expectState("error"); got["code"] != "INSTRUMENT_NOT_FOUND" {
		t.Fatalf("%v", got)
	}
}

func TestSlowConsumerIsDisconnectedNotBuffered(t *testing.T) {
	h := NewHub()
	c := newClient(httpx.Principal{UserID: "u"}, time.Now().Add(time.Hour), 4)
	h.add(c, 10, 10)
	for i := 0; i < 10; i++ {
		h.Broadcast("resync", uint64(i)) // nobody is reading c.send
	}
	select {
	case <-c.stopped:
	default:
		t.Fatal("a full queue must stop the client")
	}
	if len(c.send) != 4 || c.code != 1013 || h.Stats().SlowConsumers != 1 {
		t.Fatalf("queue=%d code=%d stats=%+v", len(c.send), c.code, h.Stats())
	}
}

func TestLimits(t *testing.T) {
	_, url := testServer(t, func(s *Server) {
		s.Limits.MaxPerUser = 1
		s.Limits.MaxSubscriptions = 1
		s.Limits.MessagesPer10s = 5
	})
	p := dial(t, url, "valid-alice")

	second := dial(t, url, "")
	second.send(map[string]string{"op": "auth", "token": "valid-alice"})
	second.expectClose(ws.StatusTryAgainLater)

	p.send(map[string]string{"op": "subscribe", "channel": "trades", "instrument": "ALPHA"})
	p.expectState("subscribed")
	p.send(map[string]string{"op": "subscribe", "channel": "trades", "instrument": "BETA"})
	if got := p.expectState("error"); got["code"] != "SUBSCRIPTION_LIMIT" {
		t.Fatalf("%v", got)
	}
	for i := 0; i < 10; i++ {
		_ = p.conn.Write(context.Background(), ws.MessageText, []byte(`{"op":"ping"}`))
	}
	p.expectClose(ws.StatusPolicyViolation)

	big := dial(t, url, "valid-carol")
	_ = big.conn.Write(context.Background(), ws.MessageText, []byte(strings.Repeat("a", 8192)))
	big.expectClose(ws.StatusMessageTooBig)
}

func TestExpiryAndRevocationCloseTheSocket(t *testing.T) {
	_, url := testServer(t, func(s *Server) {
		s.Authenticate = func(context.Context, string) (httpx.Principal, time.Time, error) {
			return httpx.Principal{UserID: "u", SessionID: "s"}, time.Now().Add(150 * time.Millisecond), nil
		}
	})
	dial(t, url, "valid-u").expectClose(4001)

	_, url = testServer(t, func(s *Server) {
		s.SessionActive = func(context.Context, string) (bool, error) { return false, nil }
	})
	dial(t, url, "valid-u").expectClose(4001)
}
