// Package orders submits and cancels orders through the engine and reads them
// back. It validates the shape of requests only; whether an order is acceptable
// is decided by the engine.
package orders

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"matchpoint/apps/api/internal/accounts"
	"matchpoint/apps/api/internal/engineclient"
	"matchpoint/apps/api/internal/httpx"
	"matchpoint/apps/api/internal/views"
	pb "matchpoint/gen/enginev1"
)

// Service handles orders.
type Service struct {
	DB       *pgxpool.Pool
	Engine   *engineclient.Client
	Accounts *accounts.Service
}

// SubmitRequest is a new order. Prices are integer cents.
type SubmitRequest struct {
	Instrument    string     `json:"instrument"`
	Side          string     `json:"side" enum:"BUY,SELL"`
	Type          string     `json:"type" enum:"LIMIT,MARKET"`
	TimeInForce   string     `json:"timeInForce,omitempty" enum:"GTC,IOC,FOK,GTD"`
	LimitPrice    int64      `json:"limitPrice,omitempty"`
	Quantity      int64      `json:"quantity"`
	ClientOrderID string     `json:"clientOrderId,omitempty"`
	ExpiresAt     *time.Time `json:"expiresAt,omitempty"`
}

// CommandResponse is the engine's authoritative answer.
type CommandResponse struct {
	Order     views.Order  `json:"order"`
	Fills     []views.Fill `json:"fills"`
	Duplicate bool         `json:"duplicate"`
	Sequence  uint64       `json:"sequence"`
}

// Detail is one order with its executions.
type Detail struct {
	Order views.Order  `json:"order"`
	Fills []views.Fill `json:"fills"`
	Meta  httpx.Meta   `json:"meta"`
}

// command translates a request, rejecting what cannot be expressed to the
// engine.
func (b SubmitRequest) command() (*pb.SubmitOrderRequest, error) {
	side, ok := pb.Side_value["SIDE_"+b.Side]
	if !ok || side == 0 {
		return nil, httpx.ErrInvalidRequest.Msg("side must be BUY or SELL")
	}
	orderType, ok := pb.OrderType_value["ORDER_TYPE_"+b.Type]
	if !ok || orderType == 0 {
		return nil, httpx.ErrInvalidRequest.Msg("type must be LIMIT or MARKET")
	}
	var tif int32
	if b.TimeInForce != "" {
		tif, ok = pb.TimeInForce_value["TIME_IN_FORCE_"+b.TimeInForce]
		if !ok || tif == 0 {
			return nil, httpx.ErrInvalidRequest.Msg("timeInForce must be GTC, IOC, FOK or GTD")
		}
	}
	if len(b.Instrument) == 0 || len(b.Instrument) > 16 {
		return nil, httpx.ErrInvalidRequest.Msg("instrument is required")
	}
	if len(b.ClientOrderID) > 64 {
		return nil, httpx.ErrInvalidRequest.Msg("clientOrderId is longer than 64 characters")
	}
	out := &pb.SubmitOrderRequest{
		Instrument: b.Instrument, Side: pb.Side(side), Type: pb.OrderType(orderType),
		TimeInForce: pb.TimeInForce(tif), LimitPrice: b.LimitPrice, Quantity: b.Quantity,
		ClientOrderId: b.ClientOrderID,
	}
	if b.ExpiresAt != nil {
		out.ExpireAtMs = b.ExpiresAt.UnixMilli()
	}
	return out, nil
}

// rejection maps an engine business rejection to the API error catalogue.
func rejection(reason pb.RejectReason) *httpx.Error {
	switch reason {
	case pb.RejectReason_REJECT_REASON_UNKNOWN_INSTRUMENT:
		return httpx.ErrInstrumentNotFound
	case pb.RejectReason_REJECT_REASON_INSTRUMENT_HALTED:
		return httpx.ErrInstrumentHalted
	case pb.RejectReason_REJECT_REASON_INSUFFICIENT_FUNDS:
		return httpx.ErrInsufficientFunds
	case pb.RejectReason_REJECT_REASON_INSUFFICIENT_INVENTORY:
		return httpx.ErrInsufficientStock
	case pb.RejectReason_REJECT_REASON_NO_LIQUIDITY:
		return httpx.ErrNoLiquidity
	case pb.RejectReason_REJECT_REASON_FOK_NOT_FILLABLE:
		return httpx.ErrNotFillable
	case pb.RejectReason_REJECT_REASON_DUPLICATE_CLIENT_ORDER_ID:
		return httpx.ErrDuplicateClientID
	case pb.RejectReason_REJECT_REASON_ORDER_NOT_FOUND:
		return httpx.ErrOrderNotFound
	case pb.RejectReason_REJECT_REASON_ORDER_NOT_CANCELLABLE:
		return httpx.ErrOrderNotCancellable
	case pb.RejectReason_REJECT_REASON_INVALID_QUANTITY:
		return httpx.ErrInvalidOrder.Msg("the quantity is below the minimum or not positive")
	case pb.RejectReason_REJECT_REASON_MAX_ORDER_SIZE:
		return httpx.ErrInvalidOrder.Msg("the quantity exceeds the maximum order size")
	case pb.RejectReason_REJECT_REASON_INVALID_PRICE:
		return httpx.ErrInvalidOrder.Msg("the price is outside the permitted range")
	case pb.RejectReason_REJECT_REASON_INVALID_TICK:
		return httpx.ErrInvalidOrder.Msg("the price is not a multiple of the tick size")
	case pb.RejectReason_REJECT_REASON_INVALID_EXPIRY:
		return httpx.ErrInvalidOrder.Msg("GTD needs a future expiresAt; other orders must not set one")
	default:
		return httpx.ErrInvalidOrder
	}
}

// Rejection details attached to the error response.
type Rejection struct {
	Reason    string       `json:"reason"`
	Order     *views.Order `json:"order,omitempty"`
	Duplicate bool         `json:"duplicate"`
}

func respond(w http.ResponseWriter, status int, response *pb.CommandResponse) error {
	outcome := response.GetOutcome()
	if reason := outcome.GetRejectReason(); reason != pb.RejectReason_REJECT_REASON_UNSPECIFIED {
		details := Rejection{Reason: views.RejectReason(reason), Duplicate: response.GetDuplicate()}
		if outcome.GetOrder() != nil {
			order := views.FromOrder(outcome.GetOrder())
			details.Order = &order
		}
		return rejection(reason).With(details)
	}
	if response.GetDuplicate() {
		status = http.StatusOK
	}
	httpx.JSON(w, status, CommandResponse{
		Order: views.FromOrder(outcome.GetOrder()), Fills: views.Fills(outcome.GetFills()),
		Duplicate: response.GetDuplicate(), Sequence: outcome.GetSequence()})
	return nil
}

func (s *Service) submit(w http.ResponseWriter, r *http.Request) error {
	accountID, err := s.Accounts.Own(r.Context())
	if err != nil {
		return err
	}
	var body SubmitRequest
	if err := httpx.Decode(w, r, &body); err != nil {
		return err
	}
	command, err := body.command()
	if err != nil {
		return err
	}
	if command.IdempotencyKey, err = accounts.IdempotencyKey(w, r); err != nil {
		return err
	}
	command.AccountId = accountID
	command.RequestId = httpx.RequestID(r.Context())

	// A client that hangs up must not cancel a command already on its way.
	response, err := s.Engine.SubmitOrder(context.WithoutCancel(r.Context()), command)
	if err != nil {
		return engineclient.Translate(err, httpx.ErrAccountNotFound)
	}
	return respond(w, http.StatusCreated, response)
}

func orderID(r *http.Request) (uint64, error) {
	id, err := strconv.ParseUint(r.PathValue("orderId"), 10, 64)
	if err != nil || id == 0 {
		return 0, httpx.ErrOrderNotFound
	}
	return id, nil
}

func (s *Service) cancel(w http.ResponseWriter, r *http.Request) error {
	accountID, err := s.Accounts.Own(r.Context())
	if err != nil {
		return err
	}
	id, err := orderID(r)
	if err != nil {
		return err
	}
	key, err := accounts.IdempotencyKey(w, r)
	if err != nil {
		return err
	}
	response, err := s.Engine.CancelOrder(context.WithoutCancel(r.Context()), &pb.CancelOrderRequest{
		RequestId: httpx.RequestID(r.Context()), AccountId: accountID, IdempotencyKey: key, OrderId: id})
	if err != nil {
		return engineclient.Translate(err, httpx.ErrOrderNotFound)
	}
	return respond(w, http.StatusOK, response)
}

const columns = `order_id, account_id, instrument, client_order_id, side, type, time_in_force, limit_price,
	quantity, filled_quantity, remaining_quantity, status, reject_reason, close_reason, updated_sequence,
	created_at, expires_at`

func scanOrder(row pgx.CollectableRow) (views.Order, error) {
	var o views.Order
	var id, sequence int64
	err := row.Scan(&id, &o.AccountID, &o.Instrument, &o.ClientOrderID, &o.Side, &o.Type, &o.TimeInForce,
		&o.LimitPrice, &o.Quantity, &o.FilledQuantity, &o.RemainingQuantity, &o.Status, &o.RejectReason,
		&o.CloseReason, &sequence, &o.CreatedAt, &o.ExpiresAt)
	o.OrderID, o.Sequence = uint64(id), uint64(sequence)
	return o, err
}

var statuses = []string{"ACCEPTED", "PARTIALLY_FILLED", "FILLED", "CANCELLED", "REJECTED", "EXPIRED"}

// OpenOrders reads the engine's live orders, newest first.
func (s *Service) OpenOrders(ctx context.Context, accountID string) ([]views.Order, uint64, error) {
	response, err := s.Engine.ListOpenOrders(ctx, &pb.ListOpenOrdersRequest{AccountId: accountID})
	if err != nil {
		return nil, 0, engineclient.Translate(err, httpx.ErrAccountNotFound)
	}
	out := make([]views.Order, 0, len(response.GetOrders()))
	for _, order := range response.GetOrders() {
		out = append(out, views.FromOrder(order))
	}
	slices.Reverse(out)
	return out, response.GetSequence(), nil
}

func (s *Service) list(w http.ResponseWriter, r *http.Request) error {
	accountID, err := s.Accounts.Own(r.Context())
	if err != nil {
		return err
	}
	page, err := httpx.ParsePage(r)
	if err != nil {
		return err
	}
	query := r.URL.Query()
	instrument := query.Get("instrument")
	status := strings.ToUpper(query.Get("status"))
	cursor := func(o views.Order) int64 { return int64(o.OrderID) }

	if status == "OPEN" {
		all, sequence, err := s.OpenOrders(r.Context(), accountID)
		if err != nil {
			return err
		}
		rows := make([]views.Order, 0, page.Limit+1)
		for _, o := range all {
			if (instrument != "" && o.Instrument != instrument) || (page.Before != 0 && int64(o.OrderID) >= page.Before) {
				continue
			}
			if rows = append(rows, o); len(rows) > page.Limit {
				break
			}
		}
		httpx.JSON(w, http.StatusOK, httpx.NewList(rows, page, cursor, httpx.Meta{Source: "engine", AsOfSequence: sequence}))
		return nil
	}
	if status != "" && !slices.Contains(statuses, status) {
		return httpx.ErrInvalidRequest.Msg("status must be OPEN or one of %s", strings.Join(statuses, ", "))
	}
	asOf, err := accounts.CheckpointSequence(r.Context(), s.DB)
	if err != nil {
		return err
	}
	rows, err := s.DB.Query(r.Context(), `SELECT `+columns+` FROM orders
		WHERE account_id = $1
		  AND ($2 = '' OR status = $2)
		  AND ($3 = '' OR instrument = $3)
		  AND ($4 = 0 OR order_id < $4)
		ORDER BY order_id DESC LIMIT $5`,
		accountID, status, instrument, page.Before, page.Limit+1)
	if err != nil {
		return err
	}
	found, err := pgx.CollectRows(rows, scanOrder)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, httpx.NewList(found, page, cursor, httpx.Meta{Source: "projection", AsOfSequence: asOf}))
	return nil
}

func (s *Service) fills(ctx context.Context, id uint64) ([]views.Fill, error) {
	rows, err := s.DB.Query(ctx, `SELECT trade_id, price, quantity FROM trades
		WHERE buy_order_id = $1 OR sell_order_id = $1 ORDER BY trade_id`, int64(id))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (views.Fill, error) {
		var f views.Fill
		var tradeID int64
		err := row.Scan(&tradeID, &f.Price, &f.Quantity)
		f.TradeID = uint64(tradeID)
		return f, err
	})
}

func (s *Service) get(w http.ResponseWriter, r *http.Request) error {
	accountID, err := s.Accounts.Own(r.Context())
	if err != nil && !errors.Is(err, httpx.ErrEngineUnavailable) {
		return err
	}
	if accountID == "" {
		accountID = httpx.Caller(r.Context()).AccountID
	}
	id, err := orderID(r)
	if err != nil {
		return err
	}
	var detail Detail
	order, err := s.Engine.GetOrder(r.Context(), &pb.GetOrderRequest{AccountId: accountID, OrderId: id})
	switch translated := engineclient.Translate(err, httpx.ErrOrderNotFound); {
	case translated == nil:
		detail.Order = views.FromOrder(order)
		detail.Meta = httpx.Meta{Source: "engine", AsOfSequence: order.GetUpdatedSequence()}
	case errors.Is(translated, httpx.ErrEngineUnavailable):
		// Serve the last projected state and say so.
		rows, err := s.DB.Query(r.Context(),
			`SELECT `+columns+` FROM orders WHERE order_id = $1 AND account_id = $2`, int64(id), accountID)
		if err != nil {
			return err
		}
		detail.Order, err = pgx.CollectExactlyOneRow(rows, scanOrder)
		if errors.Is(err, pgx.ErrNoRows) {
			return translated
		}
		if err != nil {
			return err
		}
		asOf, err := accounts.CheckpointSequence(r.Context(), s.DB)
		if err != nil {
			return err
		}
		detail.Meta = httpx.Meta{Source: "projection", AsOfSequence: asOf}
	default:
		return translated
	}
	if detail.Fills, err = s.fills(r.Context(), id); err != nil {
		return err
	}
	if detail.Fills == nil {
		detail.Fills = []views.Fill{}
	}
	httpx.JSON(w, http.StatusOK, detail)
	return nil
}

// Routes lists the order endpoints.
func (s *Service) Routes() []httpx.Route {
	return []httpx.Route{
		{Method: "POST", Path: "/api/v1/orders", Tag: "orders", Summary: "Submit an order",
			Description: "The response is the engine's durable decision. A rejection is returned as an error with the recorded order in details. " +
				"If the response is ENGINE_UNAVAILABLE the outcome is unknown: retry with the same Idempotency-Key.",
			Access: httpx.User, Limit: httpx.LimitOrders, Idempotent: true, Request: SubmitRequest{}, Response: CommandResponse{}, Status: http.StatusCreated,
			Errors: []*httpx.Error{httpx.ErrInvalidRequest, httpx.ErrInvalidOrder, httpx.ErrInsufficientFunds, httpx.ErrInsufficientStock,
				httpx.ErrInstrumentNotFound, httpx.ErrInstrumentHalted, httpx.ErrNoLiquidity, httpx.ErrNotFillable,
				httpx.ErrDuplicateClientID, httpx.ErrDuplicateRequest, httpx.ErrEngineUnavailable},
			Handler: s.submit},
		{Method: "GET", Path: "/api/v1/orders", Tag: "orders", Summary: "The caller's orders, newest first",
			Description: "status=OPEN is read from the engine; every other query is read from the projection.",
			Access:      httpx.User, Paginated: true,
			Query:    []httpx.Query{{Name: "status", Description: "OPEN or an order status"}, {Name: "instrument", Description: "symbol"}},
			Response: httpx.List[views.Order]{}, Status: http.StatusOK, Handler: s.list},
		{Method: "GET", Path: "/api/v1/orders/{orderId}", Tag: "orders", Summary: "One order with its fills",
			Access: httpx.User, Response: Detail{}, Status: http.StatusOK,
			Errors: []*httpx.Error{httpx.ErrOrderNotFound, httpx.ErrEngineUnavailable}, Handler: s.get},
		{Method: "POST", Path: "/api/v1/orders/{orderId}/cancel", Tag: "orders", Summary: "Cancel an open order",
			Access: httpx.User, Limit: httpx.LimitOrders, Idempotent: true, Response: CommandResponse{}, Status: http.StatusOK,
			Errors:  []*httpx.Error{httpx.ErrOrderNotFound, httpx.ErrOrderNotCancellable, httpx.ErrDuplicateRequest, httpx.ErrEngineUnavailable},
			Handler: s.cancel},
	}
}
