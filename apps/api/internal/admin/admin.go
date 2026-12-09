// Package admin is the operator view, restricted to administrators.
package admin

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"matchpoint/apps/api/internal/auth"
	"matchpoint/apps/api/internal/engineclient"
	"matchpoint/apps/api/internal/httpx"
	"matchpoint/apps/api/internal/metrics"
	"matchpoint/apps/api/internal/projection"
	"matchpoint/apps/api/internal/ratelimit"
	"matchpoint/apps/api/internal/views"
	"matchpoint/apps/api/internal/websocket"
	pb "matchpoint/gen/enginev1"
)

// Service serves operator endpoints.
type Service struct {
	DB         *pgxpool.Pool
	Engine     *engineclient.Client
	Projection *projection.Consumer
	Hub        *websocket.Hub
	Limiter    *ratelimit.Limiter
	Metrics    *metrics.Metrics
	Audit      auth.Auditor
	Started    time.Time

	mu      sync.Mutex
	samples []sample
}

type sample struct {
	at                       time.Time
	orders, trades, commands uint64
}

const sampleEvery, sampleKeep = 5 * time.Second, 13 // a one minute window

// Sample records engine counters so throughput can be reported.
func (s *Service) Sample(ctx context.Context) {
	ticker := time.NewTicker(sampleEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case at := <-ticker.C:
			status, err := s.Engine.GetEngineStatus(ctx, &pb.EngineStatusRequest{})
			if err != nil {
				continue
			}
			s.mu.Lock()
			// Counters restart with the engine; so does the window.
			if n := len(s.samples); n > 0 && status.GetCommandsProcessed() < s.samples[n-1].commands {
				s.samples = nil
			}
			s.samples = append(s.samples, sample{at, status.GetOrdersReceived(), status.GetTradesExecuted(), status.GetCommandsProcessed()})
			if len(s.samples) > sampleKeep {
				s.samples = s.samples[1:]
			}
			s.mu.Unlock()
		}
	}
}

type Latency struct {
	Count     uint64  `json:"count"`
	P50Micros float64 `json:"p50Micros"`
	P95Micros float64 `json:"p95Micros"`
	P99Micros float64 `json:"p99Micros"`
	MaxMicros float64 `json:"maxMicros"`
}

func latency(l *pb.LatencySummary) Latency {
	micros := func(n uint64) float64 { return float64(n) / 1000 }
	return Latency{l.GetCount(), micros(l.GetP50Nanos()), micros(l.GetP95Nanos()), micros(l.GetP99Nanos()), micros(l.GetMaxNanos())}
}

type Status struct {
	State            string            `json:"state" enum:"READY,RECOVERY_FAILED,PERSISTENCE_FAILED"`
	Failure          string            `json:"failure,omitempty"`
	EngineID         string            `json:"engineId"`
	StartedAt        time.Time         `json:"startedAt"`
	UptimeSeconds    int64             `json:"uptimeSeconds"`
	Sequence         uint64            `json:"sequence"`
	SnapshotSequence uint64            `json:"snapshotSequence"`
	Durability       string            `json:"durability"`
	WalBytes         uint64            `json:"walBytes"`
	OpenOrders       uint64            `json:"openOrders"`
	Accounts         uint64            `json:"accounts"`
	Projection       projection.Status `json:"projection"`
	ProjectionLag    uint64            `json:"projectionLag"`
	DatabaseUp       bool              `json:"databaseUp"`
	RedisUp          bool              `json:"redisUp"`
	WsConnections    int               `json:"wsConnections"`
	APIUptimeSeconds int64             `json:"apiUptimeSeconds"`
}

type Metrics struct {
	OrdersReceived    uint64  `json:"ordersReceived"`
	OrdersAccepted    uint64  `json:"ordersAccepted"`
	OrdersRejected    uint64  `json:"ordersRejected"`
	TradesExecuted    uint64  `json:"tradesExecuted"`
	OrdersClosed      uint64  `json:"ordersClosed"`
	DuplicateCommands uint64  `json:"duplicateCommands"`
	OrdersPerSecond   float64 `json:"ordersPerSecond"`
	TradesPerSecond   float64 `json:"tradesPerSecond"`
	CommandLatency    Latency `json:"commandLatency"`
	MatchingLatency   Latency `json:"matchingLatency"`
	SyncLatency       Latency `json:"syncLatency"`
	HTTPRequests      uint64  `json:"httpRequests"`
	HTTPServerErrors  uint64  `json:"httpServerErrors"`
	ErrorRate         float64 `json:"errorRate"`
	WsConnections     int     `json:"wsConnections"`
	WsMessagesSent    uint64  `json:"wsMessagesSent"`
	WsSlowConsumers   uint64  `json:"wsSlowConsumers"`
}

type Recovery struct {
	Succeeded        bool      `json:"succeeded"`
	DurationMicros   int64     `json:"durationMicros"`
	SnapshotSequence uint64    `json:"snapshotSequence"`
	ReplayedEvents   uint64    `json:"replayedEvents"`
	TruncatedBytes   uint64    `json:"truncatedBytes"`
	Warnings         []string  `json:"warnings"`
	Failure          string    `json:"failure,omitempty"`
	CompletedAt      time.Time `json:"completedAt"`
}

type Reconciliation struct {
	Consistent         bool     `json:"consistent"`
	EngineSequence     uint64   `json:"engineSequence"`
	ProjectionSequence uint64   `json:"projectionSequence"`
	EngineViolations   []string `json:"engineViolations"`
	DatabaseViolations []string `json:"databaseViolations"`
}

type SnapshotResponse struct {
	Sequence uint64 `json:"sequence"`
}

type InstrumentStatusRequest struct {
	Status string `json:"status" enum:"ACTIVE,HALTED"`
}

type InstrumentStatusResponse struct {
	Symbol string `json:"symbol"`
	Status string `json:"status" enum:"ACTIVE,HALTED"`
}

func (s *Service) engineStatus(ctx context.Context) (*pb.EngineStatus, error) {
	status, err := s.Engine.GetEngineStatus(ctx, &pb.EngineStatusRequest{})
	return status, engineclient.Translate(err, httpx.ErrNotFound)
}

func (s *Service) status(w http.ResponseWriter, r *http.Request) error {
	e, err := s.engineStatus(r.Context())
	if err != nil {
		return err
	}
	p := s.Projection.Status()
	out := Status{
		State: e.GetState().String()[len("STATE_"):], Failure: e.GetFailure(), EngineID: e.GetEngineId(),
		StartedAt: views.Millis(e.GetStartedAtMs()), UptimeSeconds: int64(time.Since(views.Millis(e.GetStartedAtMs())).Seconds()),
		Sequence: e.GetLastSequence(), SnapshotSequence: e.GetLastSnapshotSequence(), Durability: e.GetDurability(),
		WalBytes: e.GetWalBytes(), OpenOrders: e.GetOpenOrders(), Accounts: e.GetAccounts(),
		Projection: p, DatabaseUp: s.DB.Ping(r.Context()) == nil, RedisUp: s.Limiter.RedisUp(r.Context()),
		WsConnections: s.Hub.Stats().Connections, APIUptimeSeconds: int64(time.Since(s.Started).Seconds()),
	}
	if out.Sequence > p.LastSequence {
		out.ProjectionLag = out.Sequence - p.LastSequence
	}
	httpx.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) metrics(w http.ResponseWriter, r *http.Request) error {
	e, err := s.engineStatus(r.Context())
	if err != nil {
		return err
	}
	ws := s.Hub.Stats()
	out := Metrics{
		OrdersReceived: e.GetOrdersReceived(), OrdersAccepted: e.GetOrdersAccepted(), OrdersRejected: e.GetOrdersRejected(),
		TradesExecuted: e.GetTradesExecuted(), OrdersClosed: e.GetOrdersCancelled(), DuplicateCommands: e.GetDuplicateCommands(),
		CommandLatency: latency(e.GetCommandLatency()), MatchingLatency: latency(e.GetMatchingLatency()),
		SyncLatency: latency(e.GetSyncLatency()), HTTPRequests: s.Metrics.Requests.Load(),
		HTTPServerErrors: s.Metrics.ServerErrors.Load(), WsConnections: ws.Connections,
		WsMessagesSent: ws.Sent, WsSlowConsumers: ws.SlowConsumers,
	}
	if out.HTTPRequests > 0 {
		out.ErrorRate = float64(out.HTTPServerErrors) / float64(out.HTTPRequests)
	}
	s.mu.Lock()
	if n := len(s.samples); n > 1 {
		first, last := s.samples[0], s.samples[n-1]
		if seconds := last.at.Sub(first.at).Seconds(); seconds > 0 {
			out.OrdersPerSecond = float64(last.orders-first.orders) / seconds
			out.TradesPerSecond = float64(last.trades-first.trades) / seconds
		}
	}
	s.mu.Unlock()
	httpx.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) recovery(w http.ResponseWriter, r *http.Request) error {
	e, err := s.engineStatus(r.Context())
	if err != nil {
		return err
	}
	rec := e.GetRecovery()
	warnings := rec.GetWarnings()
	if warnings == nil {
		warnings = []string{}
	}
	httpx.JSON(w, http.StatusOK, Recovery{
		Succeeded: rec.GetSucceeded(), DurationMicros: rec.GetDurationMicros(), SnapshotSequence: rec.GetSnapshotSequence(),
		ReplayedEvents: rec.GetReplayedEvents(), TruncatedBytes: rec.GetTruncatedBytes(), Warnings: warnings,
		Failure: rec.GetFailure(), CompletedAt: views.Millis(rec.GetCompletedAtMs())})
	return nil
}

func (s *Service) reconcile(w http.ResponseWriter, r *http.Request) error {
	engine, err := s.Engine.Reconcile(r.Context(), &pb.ReconcileRequest{})
	if err != nil {
		return engineclient.Translate(err, httpx.ErrNotFound)
	}
	database, sequence, err := projection.Reconcile(r.Context(), s.DB)
	if err != nil {
		return err
	}
	engineViolations := engine.GetViolations()
	if engineViolations == nil {
		engineViolations = []string{}
	}
	s.Audit.Record(r, httpx.Caller(r.Context()).UserID, "admin.reconcile", nil)
	httpx.JSON(w, http.StatusOK, Reconciliation{
		Consistent: engine.GetConsistent() && len(database) == 0, EngineSequence: engine.GetSequence(),
		ProjectionSequence: sequence, EngineViolations: engineViolations, DatabaseViolations: database})
	return nil
}

func (s *Service) snapshot(w http.ResponseWriter, r *http.Request) error {
	response, err := s.Engine.TakeSnapshot(r.Context(), &pb.TakeSnapshotRequest{})
	if err != nil {
		return engineclient.Translate(err, httpx.ErrNotFound)
	}
	s.Audit.Record(r, httpx.Caller(r.Context()).UserID, "admin.snapshot", map[string]any{"sequence": response.GetSequence()})
	httpx.JSON(w, http.StatusOK, SnapshotResponse{Sequence: response.GetSequence()})
	return nil
}

func (s *Service) instrumentStatus(w http.ResponseWriter, r *http.Request) error {
	var body InstrumentStatusRequest
	if err := httpx.Decode(w, r, &body); err != nil {
		return err
	}
	value, ok := pb.InstrumentStatus_value["INSTRUMENT_STATUS_"+body.Status]
	if !ok || value == 0 {
		return httpx.ErrInvalidRequest.Msg("status must be ACTIVE or HALTED")
	}
	instrument, err := s.Engine.SetInstrumentStatus(r.Context(), &pb.SetInstrumentStatusRequest{
		RequestId: httpx.RequestID(r.Context()), Instrument: r.PathValue("symbol"), Status: pb.InstrumentStatus(value)})
	if err != nil {
		return engineclient.Translate(err, httpx.ErrInstrumentNotFound)
	}
	s.Audit.Record(r, httpx.Caller(r.Context()).UserID, "admin.instrument_status",
		map[string]any{"instrument": instrument.GetSymbol(), "status": body.Status})
	httpx.JSON(w, http.StatusOK, InstrumentStatusResponse{Symbol: instrument.GetSymbol(), Status: views.InstrumentStatus(instrument.GetStatus())})
	return nil
}

// Routes lists the administration endpoints.
func (s *Service) Routes() []httpx.Route {
	errs := []*httpx.Error{httpx.ErrForbidden, httpx.ErrEngineUnavailable}
	route := func(method, path, summary string, request, response any, handler func(http.ResponseWriter, *http.Request) error) httpx.Route {
		return httpx.Route{Method: method, Path: path, Tag: "admin", Summary: summary, Access: httpx.Admin,
			Request: request, Response: response, Status: http.StatusOK, Errors: errs, Handler: handler}
	}
	return []httpx.Route{
		route("GET", "/api/v1/admin/engine/status", "Engine and platform health", nil, Status{}, s.status),
		route("GET", "/api/v1/admin/engine/metrics", "Throughput, latency and error counts", nil, Metrics{}, s.metrics),
		route("GET", "/api/v1/admin/engine/recovery", "What the last engine start recovered", nil, Recovery{}, s.recovery),
		route("POST", "/api/v1/admin/engine/reconcile", "Check engine and database invariants", nil, Reconciliation{}, s.reconcile),
		route("POST", "/api/v1/admin/engine/snapshot", "Write an engine snapshot now", nil, SnapshotResponse{}, s.snapshot),
		route("POST", "/api/v1/admin/instruments/{symbol}/status", "Halt or resume an instrument",
			InstrumentStatusRequest{}, InstrumentStatusResponse{}, s.instrumentStatus),
	}
}
