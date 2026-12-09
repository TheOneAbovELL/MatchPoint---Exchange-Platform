// Package portfolio combines the engine's account state with trade history.
package portfolio

import (
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"matchpoint/apps/api/internal/accounts"
	"matchpoint/apps/api/internal/httpx"
	"matchpoint/apps/api/internal/orders"
	"matchpoint/apps/api/internal/views"
)

// Service builds portfolio views.
type Service struct {
	DB       *pgxpool.Pool
	Accounts *accounts.Service
	Orders   *orders.Service
}

type Portfolio struct {
	Account    views.Account `json:"account"`
	OpenOrders []views.Order `json:"openOrders"`
	Meta       httpx.Meta    `json:"meta"`
}

type Summary struct {
	Currency      string     `json:"currency"`
	CashAvailable int64      `json:"cashAvailable"`
	CashReserved  int64      `json:"cashReserved"`
	MarketValue   int64      `json:"marketValue"`
	TotalValue    int64      `json:"totalValue"`
	RealizedPnl   int64      `json:"realizedPnl"`
	UnrealizedPnl int64      `json:"unrealizedPnl"`
	OpenOrders    int        `json:"openOrders"`
	Meta          httpx.Meta `json:"meta"`
}

// Point is the realised P/L after one sale.
type Point struct {
	TradeID    int64     `json:"tradeId"`
	ExecutedAt time.Time `json:"executedAt"`
	Instrument string    `json:"instrument"`
	Realized   int64     `json:"realized"`
	Cumulative int64     `json:"cumulative"`
}

type Performance struct {
	Items []Point    `json:"items"`
	Meta  httpx.Meta `json:"meta"`
}

func (s *Service) load(r *http.Request) (views.Account, []views.Order, error) {
	id, err := s.Accounts.Own(r.Context())
	if err != nil {
		return views.Account{}, nil, err
	}
	state, err := s.Accounts.State(r.Context(), id)
	if err != nil {
		return state, nil, err
	}
	open, _, err := s.Orders.OpenOrders(r.Context(), id)
	return state, open, err
}

func (s *Service) portfolio(w http.ResponseWriter, r *http.Request) error {
	state, open, err := s.load(r)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, Portfolio{Account: state, OpenOrders: open,
		Meta: httpx.Meta{Source: "engine", AsOfSequence: state.Sequence}})
	return nil
}

func (s *Service) summary(w http.ResponseWriter, r *http.Request) error {
	a, open, err := s.load(r)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, Summary{Currency: a.Currency, CashAvailable: a.CashAvailable, CashReserved: a.CashReserved,
		MarketValue: a.MarketValue, TotalValue: a.TotalValue, RealizedPnl: a.RealizedPnl, UnrealizedPnl: a.UnrealizedPnl,
		OpenOrders: len(open), Meta: httpx.Meta{Source: "engine", AsOfSequence: a.Sequence}})
	return nil
}

const maxPoints = 500

func (s *Service) performance(w http.ResponseWriter, r *http.Request) error {
	id, err := s.Accounts.Own(r.Context())
	if err != nil {
		return err
	}
	asOf, err := accounts.CheckpointSequence(r.Context(), s.DB)
	if err != nil {
		return err
	}
	// The running total covers all sales; only the newest points are returned.
	rows, err := s.DB.Query(r.Context(), `SELECT trade_id, executed_at, instrument, seller_realized_pnl, cumulative FROM (
			SELECT trade_id, executed_at, instrument, seller_realized_pnl,
			       (sum(seller_realized_pnl) OVER (ORDER BY trade_id))::bigint AS cumulative
			FROM trades WHERE seller_account_id = $1
		) AS sales ORDER BY trade_id DESC LIMIT $2`, id, maxPoints)
	if err != nil {
		return err
	}
	points, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Point])
	if err != nil {
		return err
	}
	out := Performance{Items: make([]Point, 0, len(points)), Meta: httpx.Meta{Source: "projection", AsOfSequence: asOf}}
	for i := len(points) - 1; i >= 0; i-- {
		out.Items = append(out.Items, points[i])
	}
	httpx.JSON(w, http.StatusOK, out)
	return nil
}

// Routes lists the portfolio endpoints.
func (s *Service) Routes() []httpx.Route {
	errs := []*httpx.Error{httpx.ErrAccountNotFound, httpx.ErrEngineUnavailable}
	return []httpx.Route{
		{Method: "GET", Path: "/api/v1/portfolio", Tag: "portfolio", Summary: "Account state, holdings and open orders",
			Access: httpx.User, Response: Portfolio{}, Status: http.StatusOK, Errors: errs, Handler: s.portfolio},
		{Method: "GET", Path: "/api/v1/portfolio/summary", Tag: "portfolio", Summary: "Account totals",
			Access: httpx.User, Response: Summary{}, Status: http.StatusOK, Errors: errs, Handler: s.summary},
		{Method: "GET", Path: "/api/v1/portfolio/performance", Tag: "portfolio", Summary: "Realised P/L over time",
			Access: httpx.User, Response: Performance{}, Status: http.StatusOK, Errors: errs, Handler: s.performance},
	}
}
