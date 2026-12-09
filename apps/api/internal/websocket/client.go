package websocket

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	ws "github.com/coder/websocket"

	"matchpoint/apps/api/internal/httpx"
	"matchpoint/apps/api/internal/views"
)

// Limits bound what one client, and all of them together, can consume.
type Limits struct {
	SendQueue        int
	MaxMessageBytes  int64
	MaxConnections   int
	MaxPerUser       int
	MaxSubscriptions int
	AuthTimeout      time.Duration
	Heartbeat        time.Duration
	WriteTimeout     time.Duration
	MessagesPer10s   int
}

// DefaultLimits are used in production.
func DefaultLimits() Limits {
	return Limits{
		SendQueue: 512, MaxMessageBytes: 4096, MaxConnections: 2000, MaxPerUser: 8, MaxSubscriptions: 16,
		AuthTimeout: 5 * time.Second, Heartbeat: 20 * time.Second, WriteTimeout: 10 * time.Second, MessagesPer10s: 60,
	}
}

// Server upgrades requests and runs the protocol.
type Server struct {
	Hub    *Hub
	Limits Limits
	// Origins allowed in addition to the request's own host.
	Origins       []string
	Authenticate  func(ctx context.Context, token string) (httpx.Principal, time.Time, error)
	SessionActive func(ctx context.Context, sessionID string) (bool, error)
	Snapshot      func(ctx context.Context, instrument string) (views.OrderBook, error)
}

type request struct {
	Op         string `json:"op"`
	Channel    string `json:"channel,omitempty"`
	Instrument string `json:"instrument,omitempty"`
	AccountID  string `json:"accountId,omitempty"`
	Token      string `json:"token,omitempty"`
}

type client struct {
	send chan []byte

	mu        sync.Mutex
	principal httpx.Principal
	expires   time.Time
	books     map[string]bool
	trades    map[string]bool
	account   bool

	stopOnce sync.Once
	stopped  chan struct{}
	code     int
	reason   string
}

func newClient(principal httpx.Principal, expires time.Time, queue int) *client {
	return &client{
		send: make(chan []byte, queue), principal: principal, expires: expires,
		books: map[string]bool{}, trades: map[string]bool{}, stopped: make(chan struct{}),
	}
}

// stop asks the writer to close the connection; true for the first caller.
func (c *client) stop(code int, reason string) bool {
	first := false
	c.stopOnce.Do(func() {
		c.code, c.reason, first = code, reason, true
		close(c.stopped)
	})
	return first
}

func (c *client) userID() string { return c.principal.UserID }

func (c *client) wantsBook(instrument string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.books[instrument]
}

func (c *client) wantsTrades(instrument string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.trades[instrument]
}

// accountFeed is the account id the client subscribed to, or "".
func (c *client) accountFeed() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.account {
		return ""
	}
	return c.principal.AccountID
}

func (c *client) expiry() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.expires
}

func (s *Server) readRequest(ctx context.Context, conn *ws.Conn) (request, error) {
	var out request
	kind, data, err := conn.Read(ctx)
	if err != nil {
		return out, err
	}
	if kind != ws.MessageText || json.Unmarshal(data, &out) != nil {
		out.Op = "invalid"
	}
	return out, nil
}

// ServeHTTP authenticates with the first message, never with a URL parameter,
// so tokens do not end up in access logs.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	conn, err := ws.Accept(w, r, &ws.AcceptOptions{OriginPatterns: s.Origins})
	if err != nil {
		return // Accept has already answered
	}
	defer conn.CloseNow()
	conn.SetReadLimit(s.Limits.MaxMessageBytes)

	authCtx, cancelAuth := context.WithTimeout(r.Context(), s.Limits.AuthTimeout)
	first, err := s.readRequest(authCtx, conn)
	cancelAuth()
	if err != nil {
		return
	}
	if first.Op != "auth" {
		_ = conn.Close(4001, "authenticate first")
		return
	}
	principal, expires, err := s.Authenticate(r.Context(), first.Token)
	if err != nil {
		_ = conn.Close(4001, "authentication failed")
		return
	}
	c := newClient(principal, expires, s.Limits.SendQueue)
	if !s.Hub.add(c, s.Limits.MaxConnections, s.Limits.MaxPerUser) {
		_ = conn.Close(ws.StatusTryAgainLater, "too many connections")
		return
	}
	defer s.Hub.remove(c)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go s.write(ctx, cancel, conn, c)
	s.reply(c, "authenticated", map[string]any{"accountId": principal.AccountID, "expiresAt": expires})

	window, count := time.Now(), 0
	for {
		req, err := s.readRequest(ctx, conn)
		if err != nil {
			return
		}
		if time.Since(window) > 10*time.Second {
			window, count = time.Now(), 0
		}
		if count++; count > s.Limits.MessagesPer10s {
			c.stop(1008, "too many messages")
			<-ctx.Done()
			return
		}
		s.handle(ctx, c, req)
	}
}

// write is the only goroutine that writes to the connection.
func (s *Server) write(ctx context.Context, cancel context.CancelFunc, conn *ws.Conn, c *client) {
	defer cancel()
	heartbeat := time.NewTicker(s.Limits.Heartbeat)
	defer heartbeat.Stop()
	expiry := time.NewTimer(time.Until(c.expiry()))
	defer expiry.Stop()

	send := func(data []byte) bool {
		writeCtx, done := context.WithTimeout(ctx, s.Limits.WriteTimeout)
		defer done()
		return conn.Write(writeCtx, ws.MessageText, data) == nil
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.stopped:
			_ = conn.Close(ws.StatusCode(c.code), c.reason)
			return
		case data := <-c.send:
			if !send(data) {
				return
			}
		case <-expiry.C:
			// A new auth message may have extended the session in the meantime.
			if remaining := time.Until(c.expiry()); remaining > 0 {
				expiry.Reset(remaining)
				continue
			}
			_ = conn.Close(4001, "authentication expired")
			return
		case <-heartbeat.C:
			pingCtx, done := context.WithTimeout(ctx, s.Limits.WriteTimeout)
			err := conn.Ping(pingCtx)
			done()
			if err != nil {
				return
			}
			c.mu.Lock()
			session := c.principal.SessionID
			c.mu.Unlock()
			if active, err := s.SessionActive(ctx, session); err == nil && !active {
				_ = conn.Close(4001, "session revoked")
				return
			}
		}
	}
}

func (s *Server) enqueue(c *client, message Message) {
	data, err := json.Marshal(message)
	if err != nil {
		slog.Error("websocket: encode", "error", err)
		return
	}
	s.Hub.enqueue(c, data)
}

func (s *Server) reply(c *client, state string, extra map[string]any) {
	payload := map[string]any{"state": state}
	for k, v := range extra {
		payload[k] = v
	}
	s.enqueue(c, newMessage("connection.status", 0, state, payload))
}

func (s *Server) fail(c *client, code, message string) {
	s.reply(c, "error", map[string]any{"code": code, "message": message})
}

func (s *Server) sendSnapshot(ctx context.Context, c *client, instrument string) {
	book, err := s.Snapshot(ctx, instrument)
	if err != nil {
		e, _ := httpx.AsError(err)
		s.reply(c, "error", map[string]any{"code": e.Code, "message": e.Message, "instrument": instrument})
		return
	}
	message := newMessage("orderbook.snapshot", book.EngineSequence, instrument, book)
	message.Instrument, message.BookSequence = instrument, book.BookSequence
	s.enqueue(c, message)
}

func (s *Server) handle(ctx context.Context, c *client, req request) {
	switch req.Op {
	case "ping":
		s.reply(c, "pong", nil)
	case "auth": // extends an existing session before it expires
		principal, expires, err := s.Authenticate(ctx, req.Token)
		if err != nil || principal.UserID != c.userID() {
			c.stop(4001, "authentication failed")
			return
		}
		c.mu.Lock()
		c.principal.SessionID, c.expires = principal.SessionID, expires
		c.mu.Unlock()
		s.reply(c, "authenticated", map[string]any{"accountId": principal.AccountID, "expiresAt": expires})
	case "subscribe":
		s.subscribe(ctx, c, req)
	case "unsubscribe":
		c.mu.Lock()
		switch req.Channel {
		case "orderbook":
			delete(c.books, req.Instrument)
		case "trades":
			delete(c.trades, req.Instrument)
		case "account":
			c.account = false
		}
		c.mu.Unlock()
		s.reply(c, "unsubscribed", map[string]any{"channel": req.Channel, "instrument": req.Instrument})
	case "resync":
		if !c.wantsBook(req.Instrument) {
			s.fail(c, "NOT_SUBSCRIBED", "subscribe to the order book first")
			return
		}
		s.sendSnapshot(ctx, c, req.Instrument)
	default:
		s.fail(c, "INVALID_REQUEST", "unknown operation")
	}
}

func (s *Server) subscribe(ctx context.Context, c *client, req request) {
	c.mu.Lock()
	count := len(c.books) + len(c.trades)
	c.mu.Unlock()
	switch req.Channel {
	case "account":
		// A client may only ever name its own account.
		if c.principal.AccountID == "" || (req.AccountID != "" && req.AccountID != c.principal.AccountID) {
			s.fail(c, "FORBIDDEN", "you may only subscribe to your own account")
			return
		}
		c.mu.Lock()
		c.account = true
		c.mu.Unlock()
	case "orderbook", "trades":
		if len(req.Instrument) == 0 || len(req.Instrument) > 16 {
			s.fail(c, "INVALID_REQUEST", "instrument is required")
			return
		}
		if count >= s.Limits.MaxSubscriptions {
			s.fail(c, "SUBSCRIPTION_LIMIT", "too many subscriptions")
			return
		}
		c.mu.Lock()
		if req.Channel == "orderbook" {
			c.books[req.Instrument] = true
		} else {
			c.trades[req.Instrument] = true
		}
		c.mu.Unlock()
	default:
		s.fail(c, "INVALID_REQUEST", "channel must be orderbook, trades or account")
		return
	}
	s.reply(c, "subscribed", map[string]any{"channel": req.Channel, "instrument": req.Instrument})
	if req.Channel == "orderbook" {
		// Subscribed before reading, so deltas newer than the snapshot cannot be
		// missed; the client discards the ones the snapshot already contains.
		s.sendSnapshot(ctx, c, req.Instrument)
	}
}
