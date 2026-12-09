package harness

import "time"

// The tests declare the JSON they expect rather than importing the server's own
// types, so an accidental change to the wire format fails them.

// OrderView is an order as the API returns it.
type OrderView struct {
	OrderID           uint64    `json:"orderId"`
	Instrument        string    `json:"instrument"`
	Side              string    `json:"side"`
	Type              string    `json:"type"`
	TimeInForce       string    `json:"timeInForce"`
	LimitPrice        int64     `json:"limitPrice"`
	Quantity          int64     `json:"quantity"`
	FilledQuantity    int64     `json:"filledQuantity"`
	RemainingQuantity int64     `json:"remainingQuantity"`
	Status            string    `json:"status"`
	CreatedAt         time.Time `json:"createdAt"`
}

// FillView is one execution.
type FillView struct {
	TradeID  uint64 `json:"tradeId"`
	Price    int64  `json:"price"`
	Quantity int64  `json:"quantity"`
}

// PositionView is one holding.
type PositionView struct {
	Instrument  string `json:"instrument"`
	Available   int64  `json:"available"`
	Reserved    int64  `json:"reserved"`
	CostBasis   int64  `json:"costBasis"`
	RealizedPnl int64  `json:"realizedPnl"`
}

// AccountView is the account state.
type AccountView struct {
	AccountID     string         `json:"accountId"`
	CashAvailable int64          `json:"cashAvailable"`
	CashReserved  int64          `json:"cashReserved"`
	Positions     []PositionView `json:"positions"`
}

// BookView is a depth snapshot.
type BookView struct {
	BookSequence uint64 `json:"bookSequence"`
	Bids         []struct {
		Price    int64 `json:"price"`
		Quantity int64 `json:"quantity"`
	} `json:"bids"`
	Asks []struct {
		Price    int64 `json:"price"`
		Quantity int64 `json:"quantity"`
	} `json:"asks"`
}
