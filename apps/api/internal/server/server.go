// Package server assembles the services into one HTTP handler.
package server

import (
	"context"
	_ "embed"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"matchpoint/apps/api/internal/accounts"
	"matchpoint/apps/api/internal/admin"
	"matchpoint/apps/api/internal/audit"
	"matchpoint/apps/api/internal/auth"
	"matchpoint/apps/api/internal/config"
	"matchpoint/apps/api/internal/engineclient"
	"matchpoint/apps/api/internal/httpx"
	"matchpoint/apps/api/internal/instruments"
	"matchpoint/apps/api/internal/metrics"
	"matchpoint/apps/api/internal/middleware"
	"matchpoint/apps/api/internal/orders"
	"matchpoint/apps/api/internal/portfolio"
	"matchpoint/apps/api/internal/projection"
	"matchpoint/apps/api/internal/ratelimit"
	"matchpoint/apps/api/internal/trades"
	"matchpoint/apps/api/internal/views"
	"matchpoint/apps/api/internal/websocket"
	pb "matchpoint/gen/enginev1"
)

//go:embed docs.html
var docsHTML []byte

//go:embed docs.js
var docsJS []byte

//go:embed docs.css
var docsCSS []byte

// App is the wired application.
type App struct {
	Handler    http.Handler
	Metrics    *metrics.Metrics
	Auth       *auth.Service
	Projection *projection.Consumer
	Hub        *websocket.Hub

	engine  *engineclient.Client
	admin   *admin.Service
	closers []func()
}

// Services groups the handler sets so the route table can be built without any
// live dependency (for generating the API document).
type services struct {
	auth        *auth.Handlers
	accounts    *accounts.Service
	instruments *instruments.Service
	orders      *orders.Service
	trades      *trades.Service
	portfolio   *portfolio.Service
	admin       *admin.Service
}

func (s services) routes() []httpx.Route {
	var routes []httpx.Route
	for _, group := range [][]httpx.Route{s.auth.Routes(), s.accounts.Routes(), s.instruments.Routes(),
		s.orders.Routes(), s.trades.Routes(), s.portfolio.Routes(), s.admin.Routes()} {
		routes = append(routes, group...)
	}
	return routes
}

// Routes returns the route table alone.
func Routes() []httpx.Route {
	return services{&auth.Handlers{}, &accounts.Service{}, &instruments.Service{}, &orders.Service{},
		&trades.Service{}, &portfolio.Service{}, &admin.Service{}}.routes()
}

// New wires the application. The caller starts background work with Run.
func New(cfg config.Config, db *pgxpool.Pool) (*App, error) {
	m := metrics.New()
	engine, err := engineclient.Dial(cfg.EngineAddr, cfg.EngineToken, cfg.EngineTimeout, m.RPC)
	if err != nil {
		return nil, err
	}
	var redisClient *redis.Client
	if cfg.RedisURL != "" {
		options, err := redis.ParseURL(cfg.RedisURL)
		if err != nil {
			return nil, err
		}
		redisClient = redis.NewClient(options)
	}
	limiter := ratelimit.New(redisClient)

	authService, err := auth.NewService(db, auth.Config{AccessTTL: cfg.AccessTTL, RefreshTTL: cfg.RefreshTTL})
	if err != nil {
		return nil, err
	}
	chain := &middleware.Chain{
		Authenticate:   authService.Authenticate,
		Limiter:        limiter,
		Budgets:        middleware.Budgets{Auth: cfg.AuthPerMinute, Orders: cfg.OrdersPerMinute, API: cfg.APIPerMinute},
		Metrics:        m,
		TrustedProxies: cfg.TrustedProxies,
	}
	auditLog := &audit.Log{DB: db, Address: chain.ClientAddress}

	accountService := &accounts.Service{DB: db, Engine: engine}
	hub := websocket.NewHub()
	hub.AccountState = accountService.State
	consumer := &projection.Consumer{DB: db, Engine: engine, OnCommit: hub.PublishPrivate}
	orderService := &orders.Service{DB: db, Engine: engine, Accounts: accountService}
	adminService := &admin.Service{DB: db, Engine: engine, Projection: consumer, Hub: hub, Limiter: limiter,
		Metrics: m, Audit: auditLog, Started: time.Now()}

	set := services{
		auth: &auth.Handlers{Service: authService, Audit: auditLog, CookieSecure: cfg.CookieSecure,
			OnRegister: accountService.Open},
		accounts:    accountService,
		instruments: &instruments.Service{Engine: engine},
		orders:      orderService,
		trades:      &trades.Service{DB: db},
		portfolio:   &portfolio.Service{DB: db, Accounts: accountService, Orders: orderService},
		admin:       adminService,
	}
	routes := set.routes()

	m.Engine(engine, func() uint64 { return consumer.Status().LastSequence })
	m.Gauge("mp_ws_connections", "Open WebSocket connections.", func() float64 { return float64(hub.Stats().Connections) })
	m.Gauge("mp_ws_messages_sent", "WebSocket messages queued since start.", func() float64 { return float64(hub.Stats().Sent) })
	m.Gauge("mp_ws_slow_consumers", "Clients disconnected for falling behind.", func() float64 { return float64(hub.Stats().SlowConsumers) })
	m.Gauge("mp_projection_sequence", "Last event applied to the database.", func() float64 { return float64(consumer.Status().LastSequence) })

	mux := http.NewServeMux()
	for _, route := range routes {
		mux.Handle(route.Method+" "+route.Path, chain.Route(route))
	}

	socket := &websocket.Server{
		Hub: hub, Limits: websocket.DefaultLimits(), Origins: cfg.Origins,
		Authenticate: authService.Authenticate, SessionActive: authService.SessionActive,
		Snapshot: func(ctx context.Context, instrument string) (views.OrderBook, error) {
			book, err := engine.GetOrderBookSnapshot(ctx, &pb.OrderBookRequest{Instrument: instrument, Depth: 50})
			if err != nil {
				return views.OrderBook{}, engineclient.Translate(err, httpx.ErrInstrumentNotFound)
			}
			return views.FromBook(book), nil
		},
	}
	mux.Handle("GET /api/v1/ws", chain.Observe("/api/v1/ws", socket))

	mux.Handle("GET /healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		httpx.JSON(w, http.StatusOK, map[string]string{"status": "alive"})
	}))
	mux.Handle("GET /readyz", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		checks := map[string]string{"database": "ok", "engine": "ok", "redis": "ok"}
		status := http.StatusOK
		if err := db.Ping(ctx); err != nil {
			checks["database"], status = "unreachable", http.StatusServiceUnavailable
		}
		if err := engine.Ready(ctx); err != nil {
			checks["engine"], status = "not ready", http.StatusServiceUnavailable
		}
		// Redis is optional: its loss degrades rate limiting only.
		if !limiter.RedisUp(ctx) {
			checks["redis"] = "unavailable (limiting in memory)"
		}
		httpx.JSON(w, status, checks)
	}))

	document := OpenAPI(routes)
	mux.Handle("GET /api/openapi.json", chain.Observe("/api/openapi.json", http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) { httpx.JSON(w, http.StatusOK, document) })))
	static := func(contentType string, body []byte) http.Handler {
		return chain.Observe("/swagger", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
			w.Header().Set("Content-Type", contentType)
			_, _ = w.Write(body)
		}))
	}
	mux.Handle("GET /swagger", static("text/html; charset=utf-8", docsHTML))
	mux.Handle("GET /swagger/docs.js", static("text/javascript; charset=utf-8", docsJS))
	mux.Handle("GET /swagger/docs.css", static("text/css; charset=utf-8", docsCSS))

	// Unknown paths and methods get the same error envelope as everything else.
	fallback := chain.Observe("unmatched", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, route := range routes {
			if route.Method != r.Method && samePath(route.Path, r.URL.Path) {
				middleware.WriteError(w, r, httpx.ErrMethodNotAllowed)
				return
			}
		}
		middleware.WriteError(w, r, httpx.ErrNotFound)
	}))
	mux.Handle("/", fallback)

	app := &App{Handler: mux, Metrics: m, Auth: authService, Projection: consumer, Hub: hub,
		engine: engine, admin: adminService}
	app.closers = append(app.closers, func() { _ = engine.Close() })
	if redisClient != nil {
		app.closers = append(app.closers, func() { _ = redisClient.Close() })
	}
	return app, nil
}

func samePath(pattern, path string) bool {
	a, b := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] && !strings.HasPrefix(a[i], "{") {
			return false
		}
	}
	return true
}

// Run performs the background work until the context ends.
func (a *App) Run(ctx context.Context) {
	go a.Projection.Run(ctx)
	go a.Hub.Feed(ctx, a.engine)
	go a.admin.Sample(ctx)
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = a.Auth.PruneSessions(ctx)
			}
		}
	}()
}

// Close releases connections.
func (a *App) Close() {
	a.Hub.Close()
	for _, closer := range a.closers {
		closer()
	}
}
