// Package accounts serves account state (from the engine) and the ledger (from
// the projection).
package accounts

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"matchpoint/apps/api/internal/engineclient"
	"matchpoint/apps/api/internal/httpx"
	"matchpoint/apps/api/internal/ids"
	"matchpoint/apps/api/internal/views"
	pb "matchpoint/gen/enginev1"
)

// Service reads accounts.
type Service struct {
	DB     *pgxpool.Pool
	Engine *engineclient.Client

	opened sync.Map // account id -> struct{}, once the engine has confirmed it
}

// Open creates the engine side of an account. It is idempotent.
func (s *Service) Open(ctx context.Context, accountID string) error {
	if _, ok := s.opened.Load(accountID); ok {
		return nil
	}
	_, err := s.Engine.OpenAccount(ctx, &pb.OpenAccountRequest{RequestId: httpx.RequestID(ctx), AccountId: accountID})
	if err != nil {
		return engineclient.Translate(err, httpx.ErrAccountNotFound)
	}
	s.opened.Store(accountID, struct{}{})
	_, err = s.DB.Exec(ctx, `UPDATE accounts SET opened_at = coalesce(opened_at, now()) WHERE id = $1`, accountID)
	return err
}

// Own returns the caller's account id, opening it in the engine if needed.
func (s *Service) Own(ctx context.Context) (string, error) {
	p := httpx.Caller(ctx)
	if p.AccountID == "" {
		return "", httpx.ErrAccountNotFound.Msg("this user has no trading account")
	}
	return p.AccountID, s.Open(ctx, p.AccountID)
}

// Authorise checks the {accountId} in the path. Someone else's account is
// reported exactly like a missing one.
func (s *Service) Authorise(r *http.Request) (string, error) {
	p := httpx.Caller(r.Context())
	if id := r.PathValue("accountId"); id == "" || id != p.AccountID {
		return "", httpx.ErrAccountNotFound
	}
	return s.Own(r.Context())
}

// State is the authoritative account state.
func (s *Service) State(ctx context.Context, accountID string) (views.Account, error) {
	state, err := s.Engine.GetAccountState(ctx, &pb.GetAccountStateRequest{AccountId: accountID})
	if err != nil {
		return views.Account{}, engineclient.Translate(err, httpx.ErrAccountNotFound)
	}
	return views.FromAccount(state), nil
}

// ---------------------------------------------------------------- handlers

type Summary struct {
	ID        string    `json:"id"`
	Currency  string    `json:"currency"`
	CreatedAt time.Time `json:"createdAt"`
}

type AccountList struct {
	Items []Summary `json:"items"`
}

type Balances struct {
	AccountID     string         `json:"accountId"`
	Currency      string         `json:"currency"`
	CashAvailable int64          `json:"cashAvailable"`
	CashReserved  int64          `json:"cashReserved"`
	Assets        []AssetBalance `json:"assets"`
	Meta          httpx.Meta     `json:"meta"`
}

type AssetBalance struct {
	Instrument string `json:"instrument"`
	Available  int64  `json:"available"`
	Reserved   int64  `json:"reserved"`
}

type Positions struct {
	Items []views.Position `json:"items"`
	Meta  httpx.Meta       `json:"meta"`
}

type LedgerEntry struct {
	Sequence  int64     `json:"sequence"`
	Leg       int32     `json:"leg"`
	Asset     string    `json:"asset"`
	Bucket    string    `json:"bucket" enum:"AVAILABLE,RESERVED"`
	Amount    int64     `json:"amount"`
	EntryType string    `json:"entryType"`
	OrderID   *int64    `json:"orderId,omitempty"`
	TradeID   *int64    `json:"tradeId,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type DepositRequest struct {
	Amount int64 `json:"amount"`
}

type DepositResponse struct {
	Account   views.Account `json:"account"`
	Duplicate bool          `json:"duplicate"`
}

func (s *Service) list(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.DB.Query(r.Context(),
		`SELECT id::text, currency, created_at FROM accounts WHERE user_id = $1`, httpx.Caller(r.Context()).UserID)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Summary])
	if err != nil {
		return err
	}
	if items == nil {
		items = []Summary{}
	}
	httpx.JSON(w, http.StatusOK, AccountList{Items: items})
	return nil
}

func (s *Service) withState(render func(views.Account) any) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := s.Authorise(r)
		if err != nil {
			return err
		}
		state, err := s.State(r.Context(), id)
		if err != nil {
			return err
		}
		httpx.JSON(w, http.StatusOK, render(state))
		return nil
	}
}

// CheckpointSequence says how far the projection has got.
func CheckpointSequence(ctx context.Context, db *pgxpool.Pool) (uint64, error) {
	var sequence int64
	err := db.QueryRow(ctx, `SELECT last_sequence FROM engine_checkpoints WHERE name = 'projection'`).Scan(&sequence)
	return uint64(sequence), err
}

// A ledger cursor packs (sequence, leg); an event never has 1000 legs.
const legsPerSequence = 1000

func (s *Service) ledger(w http.ResponseWriter, r *http.Request) error {
	id, err := s.Authorise(r)
	if err != nil {
		return err
	}
	page, err := httpx.ParsePage(r)
	if err != nil {
		return err
	}
	asOf, err := CheckpointSequence(r.Context(), s.DB)
	if err != nil {
		return err
	}
	before := page.Before
	if before == 0 {
		before = 1<<63 - 1
	}
	rows, err := s.DB.Query(r.Context(), `SELECT sequence, leg, asset, bucket, amount, entry_type, order_id, trade_id, created_at
		FROM ledger_entries
		WHERE account_id = $1 AND (sequence, leg) < ($2, $3)
		ORDER BY sequence DESC, leg DESC LIMIT $4`,
		id, before/legsPerSequence, before%legsPerSequence, page.Limit+1)
	if err != nil {
		return err
	}
	entries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[LedgerEntry])
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, httpx.NewList(entries, page,
		func(e LedgerEntry) int64 { return e.Sequence*legsPerSequence + int64(e.Leg) },
		httpx.Meta{Source: "projection", AsOfSequence: asOf}))
	return nil
}

// IdempotencyKey returns the client's key, or makes one, and echoes it back so
// that an unanswered request can be retried safely.
func IdempotencyKey(w http.ResponseWriter, r *http.Request) (string, error) {
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		key = ids.UUID()
	}
	if len(key) > 128 {
		return "", httpx.ErrInvalidRequest.Msg("Idempotency-Key is longer than 128 characters")
	}
	for _, c := range key {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == ':') {
			return "", httpx.ErrInvalidRequest.Msg("Idempotency-Key may contain only letters, digits and -_.:")
		}
	}
	w.Header().Set("Idempotency-Key", key)
	return key, nil
}

func (s *Service) deposit(w http.ResponseWriter, r *http.Request) error {
	id, err := s.Authorise(r)
	if err != nil {
		return err
	}
	var body DepositRequest
	if err := httpx.Decode(w, r, &body); err != nil {
		return err
	}
	key, err := IdempotencyKey(w, r)
	if err != nil {
		return err
	}
	response, err := s.Engine.Deposit(r.Context(), &pb.DepositRequest{
		RequestId: httpx.RequestID(r.Context()), AccountId: id, IdempotencyKey: key, Amount: body.Amount})
	if err != nil {
		return engineclient.Translate(err, httpx.ErrAccountNotFound)
	}
	if response.GetOutcome().GetRejectReason() != pb.RejectReason_REJECT_REASON_UNSPECIFIED {
		return httpx.ErrDepositLimit
	}
	state, err := s.State(r.Context(), id)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, DepositResponse{Account: state, Duplicate: response.GetDuplicate()})
	return nil
}

// Routes lists the account endpoints.
func (s *Service) Routes() []httpx.Route {
	notFound := []*httpx.Error{httpx.ErrAccountNotFound}
	engineErrors := []*httpx.Error{httpx.ErrAccountNotFound, httpx.ErrEngineUnavailable}
	return []httpx.Route{
		{Method: "GET", Path: "/api/v1/accounts", Tag: "accounts", Summary: "The caller's accounts",
			Access: httpx.User, Response: AccountList{}, Status: http.StatusOK, Handler: s.list},
		{Method: "GET", Path: "/api/v1/accounts/{accountId}", Tag: "accounts", Summary: "Authoritative account state and valuation",
			Access: httpx.User, Response: views.Account{}, Status: http.StatusOK, Errors: engineErrors,
			Handler: s.withState(func(a views.Account) any { return a })},
		{Method: "GET", Path: "/api/v1/accounts/{accountId}/balances", Tag: "accounts", Summary: "Available and reserved cash and units",
			Access: httpx.User, Response: Balances{}, Status: http.StatusOK, Errors: engineErrors,
			Handler: s.withState(func(a views.Account) any {
				out := Balances{AccountID: a.AccountID, Currency: a.Currency, CashAvailable: a.CashAvailable,
					CashReserved: a.CashReserved, Assets: []AssetBalance{},
					Meta: httpx.Meta{Source: "engine", AsOfSequence: a.Sequence}}
				for _, p := range a.Positions {
					out.Assets = append(out.Assets, AssetBalance{p.Instrument, p.Available, p.Reserved})
				}
				return out
			})},
		{Method: "GET", Path: "/api/v1/accounts/{accountId}/positions", Tag: "accounts", Summary: "Holdings with average price and P/L",
			Access: httpx.User, Response: Positions{}, Status: http.StatusOK, Errors: engineErrors,
			Handler: s.withState(func(a views.Account) any {
				return Positions{Items: a.Positions, Meta: httpx.Meta{Source: "engine", AsOfSequence: a.Sequence}}
			})},
		{Method: "GET", Path: "/api/v1/accounts/{accountId}/ledger", Tag: "accounts", Summary: "Double-entry ledger postings, newest first",
			Access: httpx.User, Paginated: true, Response: httpx.List[LedgerEntry]{}, Status: http.StatusOK,
			Errors: notFound, Handler: s.ledger},
		{Method: "POST", Path: "/api/v1/accounts/{accountId}/deposits", Tag: "accounts", Summary: "Add simulated cash",
			Description: "Amount is in cents and capped at 1,000,000.00 per request. No real money is involved.",
			Access:      httpx.User, Limit: httpx.LimitOrders, Idempotent: true, Request: DepositRequest{}, Response: DepositResponse{},
			Status: http.StatusOK, Errors: []*httpx.Error{httpx.ErrAccountNotFound, httpx.ErrDepositLimit, httpx.ErrDuplicateRequest, httpx.ErrEngineUnavailable},
			Handler: s.deposit},
	}
}
