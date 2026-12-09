// Package websocket pushes market and account events to browsers.
//
// Delivery is best effort by design. Book deltas carry a per instrument
// sequence so a client can detect a gap and ask for a fresh snapshot; order and
// account messages are notifications of current state, which the client can
// always re-read over REST.
package websocket

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"matchpoint/apps/api/internal/views"
	pb "matchpoint/gen/enginev1"
)

const schemaVersion = 1

// Message is the envelope of everything the server sends.
type Message struct {
	ID            string    `json:"id"`
	Type          string    `json:"type"`
	Sequence      uint64    `json:"sequence"`
	BookSequence  uint64    `json:"bookSequence,omitempty"`
	Timestamp     time.Time `json:"timestamp"`
	SchemaVersion int       `json:"schemaVersion"`
	Instrument    string    `json:"instrument,omitempty"`
	AccountID     string    `json:"accountId,omitempty"`
	Payload       any       `json:"payload"`
}

func newMessage(kind string, sequence uint64, key string, payload any) Message {
	return Message{
		ID:   fmt.Sprintf("%d:%s:%s", sequence, kind, key),
		Type: kind, Sequence: sequence, Timestamp: time.Now().UTC(), SchemaVersion: schemaVersion, Payload: payload,
	}
}

// DeltaPayload is the changed levels; quantity zero removes a level.
type DeltaPayload struct {
	Bids []views.BookLevel `json:"bids"`
	Asks []views.BookLevel `json:"asks"`
}

// TradePayload is the public view of an execution.
type TradePayload struct {
	TradeID       uint64    `json:"tradeId"`
	Price         int64     `json:"price"`
	Quantity      int64     `json:"quantity"`
	AggressorSide string    `json:"aggressorSide"`
	ExecutedAt    time.Time `json:"executedAt"`
}

// Stats counts connection activity.
type Stats struct {
	Connections   int
	Sent          uint64
	SlowConsumers uint64
}

// Hub tracks connected clients and their subscriptions.
type Hub struct {
	mu      sync.RWMutex
	clients map[*client]struct{}

	statsMu sync.Mutex
	sent    uint64
	slow    uint64

	// AccountState supplies authoritative balances for account.updated.
	AccountState func(ctx context.Context, accountID string) (views.Account, error)
}

// NewHub creates an empty hub.
func NewHub() *Hub { return &Hub{clients: map[*client]struct{}{}} }

// Stats returns current counters.
func (h *Hub) Stats() Stats {
	h.mu.RLock()
	n := len(h.clients)
	h.mu.RUnlock()
	h.statsMu.Lock()
	defer h.statsMu.Unlock()
	return Stats{Connections: n, Sent: h.sent, SlowConsumers: h.slow}
}

// add registers a client unless a connection limit is reached.
func (h *Hub) add(c *client, maxTotal, maxPerUser int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.clients) >= maxTotal {
		return false
	}
	mine := 0
	for other := range h.clients {
		if other.userID() == c.userID() {
			mine++
		}
	}
	if mine >= maxPerUser {
		return false
	}
	h.clients[c] = struct{}{}
	return true
}

func (h *Hub) remove(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, c)
}

// Close disconnects everyone, for shutdown.
func (h *Hub) Close() {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		c.stop(1001, "server shutting down")
	}
}

// deliver encodes once and queues for every client the filter accepts.
func (h *Hub) deliver(message Message, wants func(*client) bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var encoded []byte
	for c := range h.clients {
		if !wants(c) {
			continue
		}
		if encoded == nil {
			var err error
			if encoded, err = json.Marshal(message); err != nil {
				slog.Error("websocket: encode", "error", err)
				return
			}
		}
		h.enqueue(c, encoded)
	}
}

// enqueue never blocks. A client that cannot keep up is disconnected rather
// than allowed to hold unbounded memory; it reconnects and resynchronises.
func (h *Hub) enqueue(c *client, encoded []byte) {
	select {
	case c.send <- encoded:
		h.statsMu.Lock()
		h.sent++
		h.statsMu.Unlock()
	default:
		if c.stop(1013, "slow consumer") {
			h.statsMu.Lock()
			h.slow++
			h.statsMu.Unlock()
		}
	}
}

// Broadcast sends a connection status notice to every client.
func (h *Hub) Broadcast(state string, sequence uint64) {
	h.deliver(newMessage("connection.status", sequence, state, map[string]any{"state": state}),
		func(*client) bool { return true })
}

// PublishMarket sends the public effects of a committed batch.
func (h *Hub) PublishMarket(batch *pb.EventBatch) {
	events := batch.GetEvents()
	if len(events) == 0 {
		return
	}
	last := events[len(events)-1].GetSequence()
	for _, event := range events {
		switch body := event.GetBody().(type) {
		case *pb.Event_TradeExecuted:
			t := body.TradeExecuted
			message := newMessage("trade.executed", event.GetSequence(), t.GetInstrument(), TradePayload{
				TradeID: t.GetTradeId(), Price: t.GetPrice(), Quantity: t.GetQuantity(),
				AggressorSide: views.Side(t.GetAggressorSide()), ExecutedAt: views.Millis(batch.GetTimestampMs())})
			message.Instrument = t.GetInstrument()
			h.deliver(message, func(c *client) bool { return c.wantsTrades(t.GetInstrument()) })
		case *pb.Event_InstrumentStatusChanged:
			s := body.InstrumentStatusChanged
			message := newMessage("market.status", event.GetSequence(), s.GetInstrument(),
				map[string]any{"status": views.InstrumentStatus(s.GetStatus())})
			message.Instrument = s.GetInstrument()
			h.deliver(message, func(c *client) bool { return c.wantsBook(s.GetInstrument()) || c.wantsTrades(s.GetInstrument()) })
		}
	}
	for _, delta := range batch.GetBookDeltas() {
		message := newMessage("orderbook.delta", last, delta.GetInstrument(),
			DeltaPayload{Bids: views.Levels(delta.GetBids()), Asks: views.Levels(delta.GetAsks())})
		message.Instrument = delta.GetInstrument()
		message.BookSequence = delta.GetBookSequence()
		instrument := delta.GetInstrument()
		h.deliver(message, func(c *client) bool { return c.wantsBook(instrument) })
	}
}

func (h *Hub) subscribedAccounts() map[string]bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := map[string]bool{}
	for c := range h.clients {
		if id := c.accountFeed(); id != "" {
			out[id] = true
		}
	}
	return out
}

// PublishPrivate sends order and account notifications to their owners. It is
// called after the projection commits, so a client that re-reads on receipt
// sees the change.
func (h *Hub) PublishPrivate(ctx context.Context, batches []*pb.EventBatch) {
	interested := h.subscribedAccounts()
	if len(interested) == 0 {
		return
	}
	touched := map[string]uint64{}
	// The latest state of each order within this group.
	orders := map[uint64]*pb.Order{}
	var order []uint64
	note := func(o *pb.Order) {
		if !interested[o.GetAccountId()] {
			return
		}
		if _, seen := orders[o.GetOrderId()]; !seen {
			order = append(order, o.GetOrderId())
		}
		orders[o.GetOrderId()] = o
	}
	for _, batch := range batches {
		for _, event := range batch.GetEvents() {
			switch body := event.GetBody().(type) {
			case *pb.Event_OrderAccepted:
				note(body.OrderAccepted.GetOrder())
			case *pb.Event_OrderRejected:
				note(body.OrderRejected.GetOrder())
			case *pb.Event_TradeExecuted:
				note(body.TradeExecuted.GetMakerOrder())
				note(body.TradeExecuted.GetTakerOrder())
			case *pb.Event_OrderClosed:
				note(body.OrderClosed.GetOrder())
			}
			for _, posting := range event.GetPostings() {
				if interested[posting.GetAccountId()] {
					touched[posting.GetAccountId()] = event.GetSequence()
				}
			}
		}
	}
	for _, id := range order {
		o := orders[id]
		account := o.GetAccountId()
		message := newMessage("order.updated", o.GetUpdatedSequence(), fmt.Sprint(id), views.FromOrder(o))
		message.AccountID, message.Instrument = account, o.GetInstrument()
		h.deliver(message, func(c *client) bool { return c.accountFeed() == account })
	}
	for account, sequence := range touched {
		state, err := h.AccountState(ctx, account)
		if err != nil {
			slog.Warn("websocket: account state", "error", err)
			continue
		}
		message := newMessage("account.updated", sequence, account, state)
		message.AccountID = account
		h.deliver(message, func(c *client) bool { return c.accountFeed() == account })
	}
}
