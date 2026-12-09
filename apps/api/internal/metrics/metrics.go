// Package metrics exposes Prometheus metrics for the API, and re-exports the
// engine's own counters, which the engine reports over gRPC.
package metrics

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"google.golang.org/grpc/status"

	pb "matchpoint/gen/enginev1"
)

// Metrics holds the instruments.
type Metrics struct {
	registry *prometheus.Registry
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
	rpc      *prometheus.HistogramVec
	rpcErrs  *prometheus.CounterVec

	Requests     atomic.Uint64
	ServerErrors atomic.Uint64
}

// New registers the API metrics.
func New() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "mp_http_requests_total", Help: "HTTP requests handled."}, []string{"route", "method", "status"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "mp_http_request_duration_seconds", Help: "HTTP request latency.",
			Buckets: []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5}}, []string{"route", "method"}),
		rpc: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "mp_engine_rpc_duration_seconds", Help: "Engine RPC latency seen by the API.",
			Buckets: []float64{.0005, .001, .0025, .005, .01, .025, .05, .1, .5, 1}}, []string{"method"}),
		rpcErrs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "mp_engine_rpc_errors_total", Help: "Failed engine RPCs."}, []string{"method", "code"}),
	}
	m.registry.MustRegister(m.requests, m.duration, m.rpc, m.rpcErrs,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// HTTP records a finished request.
func (m *Metrics) HTTP(route, method string, code int, elapsed time.Duration) {
	m.requests.WithLabelValues(route, method, strconv.Itoa(code)).Inc()
	m.duration.WithLabelValues(route, method).Observe(elapsed.Seconds())
	m.Requests.Add(1)
	if code >= 500 {
		m.ServerErrors.Add(1)
	}
}

// RPC records a finished engine call.
func (m *Metrics) RPC(method string, elapsed time.Duration, err error) {
	m.rpc.WithLabelValues(method).Observe(elapsed.Seconds())
	if err != nil {
		m.rpcErrs.WithLabelValues(method, status.Code(err).String()).Inc()
	}
}

// Gauge registers a value read at scrape time.
func (m *Metrics) Gauge(name, help string, read func() float64) {
	m.registry.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: name, Help: help}, read))
}

// Handler serves the exposition format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// Engine registers a collector that queries the engine on each scrape.
func (m *Metrics) Engine(engine pb.MatchingEngineClient, projected func() uint64) {
	m.registry.MustRegister(&engineCollector{engine: engine, projected: projected})
}

type engineCollector struct {
	engine    pb.MatchingEngineClient
	projected func() uint64
	mu        sync.Mutex
}

func desc(name, help string, labels ...string) *prometheus.Desc {
	return prometheus.NewDesc(name, help, labels, nil)
}

var (
	engineUp      = desc("mp_engine_up", "1 when the engine is ready.")
	ordersTotal   = desc("mp_engine_orders_total", "Orders by outcome since engine start.", "outcome")
	tradesTotal   = desc("mp_engine_trades_total", "Executions since engine start.")
	closedTotal   = desc("mp_engine_orders_closed_total", "Orders cancelled or expired since engine start.")
	duplicates    = desc("mp_engine_duplicate_commands_total", "Commands answered from the idempotency record.")
	walSequence   = desc("mp_engine_sequence", "Last committed event sequence.")
	walBytes      = desc("mp_engine_wal_bytes", "Size of the write-ahead log.")
	openOrders    = desc("mp_engine_open_orders", "Resting orders.")
	accounts      = desc("mp_engine_accounts", "Trading accounts.")
	recovery      = desc("mp_engine_recovery_duration_seconds", "Duration of the last recovery.")
	snapshotSeq   = desc("mp_engine_snapshot_sequence", "Sequence of the newest snapshot.")
	started       = desc("mp_engine_start_time_seconds", "When the engine process started.")
	latency       = desc("mp_engine_latency_seconds", "Engine latency percentiles since start.", "stage", "quantile")
	projectionLag = desc("mp_projection_lag_events", "Committed events not yet in the database.")
)

func (c *engineCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{engineUp, ordersTotal, tradesTotal, closedTotal, duplicates, walSequence,
		walBytes, openOrders, accounts, recovery, snapshotSeq, started, latency, projectionLag} {
		ch <- d
	}
}

func (c *engineCollector) Collect(ch chan<- prometheus.Metric) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s, err := c.engine.GetEngineStatus(ctx, &pb.EngineStatusRequest{})
	gauge := func(d *prometheus.Desc, v float64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, labels...)
	}
	counter := func(d *prometheus.Desc, v uint64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.CounterValue, float64(v), labels...)
	}
	if err != nil || s.GetState() != pb.EngineStatus_STATE_READY {
		gauge(engineUp, 0)
		return
	}
	gauge(engineUp, 1)
	counter(ordersTotal, s.GetOrdersReceived(), "received")
	counter(ordersTotal, s.GetOrdersAccepted(), "accepted")
	counter(ordersTotal, s.GetOrdersRejected(), "rejected")
	counter(tradesTotal, s.GetTradesExecuted())
	counter(closedTotal, s.GetOrdersCancelled())
	counter(duplicates, s.GetDuplicateCommands())
	gauge(walSequence, float64(s.GetLastSequence()))
	gauge(walBytes, float64(s.GetWalBytes()))
	gauge(openOrders, float64(s.GetOpenOrders()))
	gauge(accounts, float64(s.GetAccounts()))
	gauge(recovery, float64(s.GetRecovery().GetDurationMicros())/1e6)
	gauge(snapshotSeq, float64(s.GetLastSnapshotSequence()))
	gauge(started, float64(s.GetStartedAtMs())/1e3)
	for stage, l := range map[string]*pb.LatencySummary{
		"command": s.GetCommandLatency(), "matching": s.GetMatchingLatency(), "sync": s.GetSyncLatency()} {
		gauge(latency, float64(l.GetP50Nanos())/1e9, stage, "0.5")
		gauge(latency, float64(l.GetP95Nanos())/1e9, stage, "0.95")
		gauge(latency, float64(l.GetP99Nanos())/1e9, stage, "0.99")
	}
	lag := float64(0)
	if done := c.projected(); s.GetLastSequence() > done {
		lag = float64(s.GetLastSequence() - done)
	}
	gauge(projectionLag, lag)
}
