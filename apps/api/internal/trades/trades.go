// Package trades serves executions from the projection.
package trades

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"matchpoint/apps/api/internal/accounts"
	"matchpoint/apps/api/internal/httpx"
)

// Service reads trades.
type Service struct {
	DB *pgxpool.Pool
}

// Trade is an execution. Counterparties are never disclosed: side, orderId and
// realizedPnl are present only for the caller's own trades.
type Trade struct {
	TradeID       int64     `json:"tradeId"`
	Sequence      int64     `json:"sequence"`
	Instrument    string    `json:"instrument"`
	Price         int64     `json:"price"`
	Quantity      int64     `json:"quantity"`
	AggressorSide string    `json:"aggressorSide" enum:"BUY,SELL"`
	ExecutedAt    time.Time `json:"executedAt"`
	Side          string    `json:"side,omitempty" enum:"BUY,SELL"`
	OrderID       int64     `json:"orderId,omitempty"`
	BuyOrderID    int64     `json:"buyOrderId,omitempty"`
	SellOrderID   int64     `json:"sellOrderId,omitempty"`
	RealizedPnl   *int64    `json:"realizedPnl,omitempty"`
}

type record struct {
	trade         Trade
	buyer, seller string
	realized      int64
}

const columns = `trade_id, sequence, instrument, price, quantity, aggressor_side, executed_at,
	buy_order_id, sell_order_id, buyer_account_id, seller_account_id, seller_realized_pnl`

func scan(row pgx.CollectableRow) (record, error) {
	var r record
	t := &r.trade
	err := row.Scan(&t.TradeID, &t.Sequence, &t.Instrument, &t.Price, &t.Quantity, &t.AggressorSide, &t.ExecutedAt,
		&t.BuyOrderID, &t.SellOrderID, &r.buyer, &r.seller, &r.realized)
	return r, err
}

// forAccount returns the view of a trade that an account is entitled to.
func (r record) forAccount(accountID string) Trade {
	t := r.trade
	switch accountID {
	case "": // never matches a party
	case r.buyer:
		t.Side, t.OrderID = "BUY", t.BuyOrderID
		return t
	case r.seller:
		t.Side, t.OrderID = "SELL", t.SellOrderID
		realized := r.realized
		t.RealizedPnl = &realized
		return t
	}
	t.BuyOrderID, t.SellOrderID = 0, 0
	return t
}

func (s *Service) list(w http.ResponseWriter, r *http.Request) error {
	page, err := httpx.ParsePage(r)
	if err != nil {
		return err
	}
	query := r.URL.Query()
	instrument := query.Get("instrument")
	account := httpx.Caller(r.Context()).AccountID
	scope := query.Get("scope")
	switch scope {
	case "", "mine":
		if account == "" {
			return httpx.ErrAccountNotFound.Msg("this user has no trading account")
		}
	case "market":
		account = ""
		if instrument == "" {
			return httpx.ErrInvalidRequest.Msg("the market tape needs an instrument")
		}
	default:
		return httpx.ErrInvalidRequest.Msg("scope must be mine or market")
	}
	asOf, err := accounts.CheckpointSequence(r.Context(), s.DB)
	if err != nil {
		return err
	}

	// Two index scans are cheaper than an OR across buyer and seller.
	source := `SELECT ` + columns + ` FROM trades
		WHERE ($1 = '' OR instrument = $1) AND ($2 = 0 OR trade_id < $2)
		ORDER BY trade_id DESC LIMIT $3`
	args := []any{instrument, page.Before, page.Limit + 1}
	if account != "" {
		source = `SELECT * FROM (
			(SELECT ` + columns + ` FROM trades WHERE buyer_account_id = $4 AND ($1 = '' OR instrument = $1)
			   AND ($2 = 0 OR trade_id < $2) ORDER BY trade_id DESC LIMIT $3)
			UNION ALL
			(SELECT ` + columns + ` FROM trades WHERE seller_account_id = $4 AND ($1 = '' OR instrument = $1)
			   AND ($2 = 0 OR trade_id < $2) ORDER BY trade_id DESC LIMIT $3)
		) AS mine ORDER BY trade_id DESC LIMIT $3`
		args = append(args, account)
	}
	rows, err := s.DB.Query(r.Context(), source, args...)
	if err != nil {
		return err
	}
	records, err := pgx.CollectRows(rows, scan)
	if err != nil {
		return err
	}
	items := make([]Trade, 0, len(records))
	for _, rec := range records {
		items = append(items, rec.forAccount(account))
	}
	httpx.JSON(w, http.StatusOK, httpx.NewList(items, page,
		func(t Trade) int64 { return t.TradeID }, httpx.Meta{Source: "projection", AsOfSequence: asOf}))
	return nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request) error {
	id, err := strconv.ParseInt(r.PathValue("tradeId"), 10, 64)
	if err != nil {
		return httpx.ErrTradeNotFound
	}
	account := httpx.Caller(r.Context()).AccountID
	rows, err := s.DB.Query(r.Context(), `SELECT `+columns+` FROM trades
		WHERE trade_id = $1 AND (buyer_account_id = $2 OR seller_account_id = $2)`, id, account)
	if err != nil {
		return err
	}
	found, err := pgx.CollectExactlyOneRow(rows, scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.ErrTradeNotFound
	}
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, found.forAccount(account))
	return nil
}

// Routes lists the trade endpoints.
func (s *Service) Routes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/v1/trades", Tag: "trades", Summary: "Executions, newest first",
			Access: httpx.User, Paginated: true,
			Query: []httpx.Query{{Name: "scope", Description: "mine (default) or market"},
				{Name: "instrument", Description: "symbol; required for scope=market"}},
			Response: httpx.List[Trade]{}, Status: http.StatusOK, Errors: []*httpx.Error{httpx.ErrInvalidRequest}, Handler: s.list},
		{Method: "GET", Path: "/api/v1/trades/{tradeId}", Tag: "trades", Summary: "One of the caller's trades",
			Access: httpx.User, Response: Trade{}, Status: http.StatusOK, Errors: []*httpx.Error{httpx.ErrTradeNotFound}, Handler: s.get},
	}
}
