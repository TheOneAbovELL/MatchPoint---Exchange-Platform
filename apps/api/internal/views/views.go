// Package views defines the JSON shapes of market and trading data, and their
// conversion from the engine contract. Prices and cash are integers in minor
// units (cents); quantities are whole units.
package views

import (
	"strings"
	"time"

	pb "matchpoint/gen/enginev1"
)

// Order is the JSON view of an order.
type Order struct {
	OrderID           uint64     `json:"orderId"`
	AccountID         string     `json:"accountId"`
	Instrument        string     `json:"instrument"`
	ClientOrderID     string     `json:"clientOrderId,omitempty"`
	Side              string     `json:"side" enum:"BUY,SELL"`
	Type              string     `json:"type" enum:"LIMIT,MARKET"`
	TimeInForce       string     `json:"timeInForce" enum:"GTC,IOC,FOK,GTD"`
	LimitPrice        int64      `json:"limitPrice"`
	Quantity          int64      `json:"quantity"`
	FilledQuantity    int64      `json:"filledQuantity"`
	RemainingQuantity int64      `json:"remainingQuantity"`
	Status            string     `json:"status" enum:"ACCEPTED,PARTIALLY_FILLED,FILLED,CANCELLED,REJECTED,EXPIRED"`
	RejectReason      string     `json:"rejectReason,omitempty"`
	CloseReason       string     `json:"closeReason,omitempty"`
	Sequence          uint64     `json:"sequence"`
	CreatedAt         time.Time  `json:"createdAt"`
	ExpiresAt         *time.Time `json:"expiresAt,omitempty"`
}

// Fill is one execution of an incoming order.
type Fill struct {
	TradeID  uint64 `json:"tradeId"`
	Price    int64  `json:"price"`
	Quantity int64  `json:"quantity"`
}

// BookLevel is the aggregate at one price.
type BookLevel struct {
	Price    int64  `json:"price"`
	Quantity int64  `json:"quantity"`
	Orders   uint32 `json:"orders"`
}

// OrderBook is a depth snapshot.
type OrderBook struct {
	Instrument     string      `json:"instrument"`
	BookSequence   uint64      `json:"bookSequence"`
	EngineSequence uint64      `json:"engineSequence"`
	Status         string      `json:"status" enum:"ACTIVE,HALTED"`
	LastPrice      int64       `json:"lastPrice"`
	Bids           []BookLevel `json:"bids"`
	Asks           []BookLevel `json:"asks"`
}

// Position is a holding in one instrument.
type Position struct {
	Instrument    string `json:"instrument"`
	Available     int64  `json:"available"`
	Reserved      int64  `json:"reserved"`
	Quantity      int64  `json:"quantity"`
	AveragePrice  int64  `json:"averagePrice"`
	CostBasis     int64  `json:"costBasis"`
	MarkPrice     int64  `json:"markPrice"`
	MarketValue   int64  `json:"marketValue"`
	UnrealizedPnl int64  `json:"unrealizedPnl"`
	RealizedPnl   int64  `json:"realizedPnl"`
}

// Account is the engine's authoritative account state with derived values.
type Account struct {
	AccountID     string     `json:"accountId"`
	Currency      string     `json:"currency"`
	CashAvailable int64      `json:"cashAvailable"`
	CashReserved  int64      `json:"cashReserved"`
	CashTotal     int64      `json:"cashTotal"`
	MarketValue   int64      `json:"marketValue"`
	TotalValue    int64      `json:"totalValue"`
	RealizedPnl   int64      `json:"realizedPnl"`
	UnrealizedPnl int64      `json:"unrealizedPnl"`
	Positions     []Position `json:"positions"`
	Sequence      uint64     `json:"sequence"`
}

// Instrument is configuration plus live market data.
type Instrument struct {
	Symbol         string `json:"symbol"`
	DisplayName    string `json:"displayName"`
	Status         string `json:"status" enum:"ACTIVE,HALTED"`
	TickSize       int64  `json:"tickSize"`
	MinQuantity    int64  `json:"minQuantity"`
	MaxQuantity    int64  `json:"maxQuantity"`
	MaxPrice       int64  `json:"maxPrice"`
	ReferencePrice int64  `json:"referencePrice"`
	LastPrice      int64  `json:"lastPrice"`
	BestBid        int64  `json:"bestBid"`
	BestAsk        int64  `json:"bestAsk"`
	Spread         int64  `json:"spread"`
	Volume         int64  `json:"volume"`
	TradeCount     uint64 `json:"tradeCount"`
}

// Enum names without their protobuf prefixes. Zero values read as "" for
// optional reasons and "UNSPECIFIED" elsewhere.

func Side(s pb.Side) string           { return strings.TrimPrefix(s.String(), "SIDE_") }
func OrderType(t pb.OrderType) string { return strings.TrimPrefix(t.String(), "ORDER_TYPE_") }
func TimeInForce(t pb.TimeInForce) string {
	return strings.TrimPrefix(t.String(), "TIME_IN_FORCE_")
}
func Status(s pb.OrderStatus) string { return strings.TrimPrefix(s.String(), "ORDER_STATUS_") }
func InstrumentStatus(s pb.InstrumentStatus) string {
	return strings.TrimPrefix(s.String(), "INSTRUMENT_STATUS_")
}
func Bucket(b pb.Bucket) string { return strings.TrimPrefix(b.String(), "BUCKET_") }

func RejectReason(r pb.RejectReason) string {
	if r == pb.RejectReason_REJECT_REASON_UNSPECIFIED {
		return ""
	}
	return strings.TrimPrefix(r.String(), "REJECT_REASON_")
}

func CloseReason(r pb.CloseReason) string {
	if r == pb.CloseReason_CLOSE_REASON_UNSPECIFIED {
		return ""
	}
	return strings.TrimPrefix(r.String(), "CLOSE_REASON_")
}

// Millis converts an engine timestamp.
func Millis(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

// FromOrder converts an engine order.
func FromOrder(o *pb.Order) Order {
	out := Order{
		OrderID:           o.GetOrderId(),
		AccountID:         o.GetAccountId(),
		Instrument:        o.GetInstrument(),
		ClientOrderID:     o.GetClientOrderId(),
		Side:              Side(o.GetSide()),
		Type:              OrderType(o.GetType()),
		TimeInForce:       TimeInForce(o.GetTimeInForce()),
		LimitPrice:        o.GetLimitPrice(),
		Quantity:          o.GetQuantity(),
		FilledQuantity:    o.GetFilledQuantity(),
		RemainingQuantity: o.GetRemainingQuantity(),
		Status:            Status(o.GetStatus()),
		RejectReason:      RejectReason(o.GetRejectReason()),
		CloseReason:       CloseReason(o.GetCloseReason()),
		Sequence:          o.GetUpdatedSequence(),
		CreatedAt:         Millis(o.GetCreatedAtMs()),
	}
	if o.GetExpireAtMs() != 0 {
		expires := Millis(o.GetExpireAtMs())
		out.ExpiresAt = &expires
	}
	return out
}

// Fills converts execution summaries.
func Fills(in []*pb.Fill) []Fill {
	out := make([]Fill, 0, len(in))
	for _, f := range in {
		out = append(out, Fill{TradeID: f.GetTradeId(), Price: f.GetPrice(), Quantity: f.GetQuantity()})
	}
	return out
}

// Levels converts book levels.
func Levels(in []*pb.BookLevel) []BookLevel {
	out := make([]BookLevel, 0, len(in))
	for _, l := range in {
		out = append(out, BookLevel{Price: l.GetPrice(), Quantity: l.GetQuantity(), Orders: l.GetOrderCount()})
	}
	return out
}

// FromBook converts a depth snapshot.
func FromBook(b *pb.OrderBookSnapshot) OrderBook {
	return OrderBook{
		Instrument:     b.GetInstrument(),
		BookSequence:   b.GetBookSequence(),
		EngineSequence: b.GetEngineSequence(),
		Status:         InstrumentStatus(b.GetStatus()),
		LastPrice:      b.GetLastPrice(),
		Bids:           Levels(b.GetBids()),
		Asks:           Levels(b.GetAsks()),
	}
}

// FromAccount converts account state and derives valuation figures.
//
// Valuation rule: a holding is marked at the last trade price, or at the
// instrument's reference price before its first trade. Unrealised P/L is market
// value minus average-cost basis.
func FromAccount(a *pb.AccountState) Account {
	out := Account{
		AccountID:     a.GetAccountId(),
		Currency:      a.GetCurrency(),
		CashAvailable: a.GetCashAvailable(),
		CashReserved:  a.GetCashReserved(),
		CashTotal:     a.GetCashAvailable() + a.GetCashReserved(),
		Positions:     make([]Position, 0, len(a.GetPositions())),
		Sequence:      a.GetSequence(),
	}
	for _, p := range a.GetPositions() {
		quantity := p.GetAvailable() + p.GetReserved()
		position := Position{
			Instrument:  p.GetInstrument(),
			Available:   p.GetAvailable(),
			Reserved:    p.GetReserved(),
			Quantity:    quantity,
			CostBasis:   p.GetCostBasis(),
			MarkPrice:   p.GetMarkPrice(),
			MarketValue: quantity * p.GetMarkPrice(),
			RealizedPnl: p.GetRealizedPnl(),
		}
		if quantity > 0 {
			position.AveragePrice = (p.GetCostBasis() + quantity/2) / quantity
			position.UnrealizedPnl = position.MarketValue - p.GetCostBasis()
		}
		out.MarketValue += position.MarketValue
		out.RealizedPnl += position.RealizedPnl
		out.UnrealizedPnl += position.UnrealizedPnl
		out.Positions = append(out.Positions, position)
	}
	out.TotalValue = out.CashTotal + out.MarketValue
	return out
}

// FromInstrument converts an instrument summary.
func FromInstrument(s *pb.InstrumentSummary) Instrument {
	c := s.GetInstrument()
	out := Instrument{
		Symbol:         c.GetSymbol(),
		DisplayName:    c.GetDisplayName(),
		Status:         InstrumentStatus(c.GetStatus()),
		TickSize:       c.GetTickSize(),
		MinQuantity:    c.GetMinQuantity(),
		MaxQuantity:    c.GetMaxQuantity(),
		MaxPrice:       c.GetMaxPrice(),
		ReferencePrice: c.GetReferencePrice(),
		LastPrice:      s.GetLastPrice(),
		BestBid:        s.GetBestBid(),
		BestAsk:        s.GetBestAsk(),
		Volume:         s.GetTradedVolume(),
		TradeCount:     s.GetTradeCount(),
	}
	if out.BestBid > 0 && out.BestAsk > 0 {
		out.Spread = out.BestAsk - out.BestBid
	}
	return out
}
