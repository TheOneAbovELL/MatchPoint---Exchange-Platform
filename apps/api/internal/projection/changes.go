package projection

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"matchpoint/apps/api/internal/views"
	pb "matchpoint/gen/enginev1"
)

// changes is the net effect of many events. One transaction writes each order,
// balance and position once however often it changed, and copies the journal
// rows in bulk; writing event by event could not keep up with the engine.

type key struct{ account, asset string }

type orderChange struct {
	order *pb.Order
	at    time.Time
}

type balanceChange struct {
	available, reserved, sequence int64
}

type positionChange struct {
	cost, realized, sequence int64
}

type changes struct {
	// Statements without a useful way to combine them, run before everything.
	instruments []func(*pgx.Batch)
	orders      map[uint64]orderChange
	trades      [][]any
	ledger      [][]any
	balances    map[key]*balanceChange
	positions   map[key]*positionChange
}

func newChanges() *changes {
	return &changes{orders: map[uint64]orderChange{}, balances: map[key]*balanceChange{}, positions: map[key]*positionChange{}}
}

func (c *changes) order(o *pb.Order, at time.Time) {
	if known, ok := c.orders[o.GetOrderId()]; !ok || known.order.GetUpdatedSequence() < o.GetUpdatedSequence() {
		c.orders[o.GetOrderId()] = orderChange{o, at}
	}
}

func (c *changes) position(account, instrument string, cost, realized, seq int64) {
	k := key{account, instrument}
	p := c.positions[k]
	if p == nil {
		p = &positionChange{}
		c.positions[k] = p
	}
	p.cost += cost
	p.realized += realized
	p.sequence = seq
}

func (c *changes) add(batch *pb.EventBatch, event *pb.Event) error {
	seq := int64(event.GetSequence())
	at := views.Millis(batch.GetTimestampMs())
	var entryType string
	var orderID, tradeID *int64
	ref := func(id uint64) *int64 { v := int64(id); return &v }

	switch body := event.GetBody().(type) {
	case *pb.Event_EngineInitialized:
		for _, i := range body.EngineInitialized.GetInstruments() {
			c.instruments = append(c.instruments, func(b *pgx.Batch) {
				b.Queue(`INSERT INTO instruments (symbol, display_name, status, tick_size, min_quantity, max_quantity, max_price, reference_price, updated_sequence)
					VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
					ON CONFLICT (symbol) DO UPDATE SET display_name = EXCLUDED.display_name, status = EXCLUDED.status,
						tick_size = EXCLUDED.tick_size, min_quantity = EXCLUDED.min_quantity, max_quantity = EXCLUDED.max_quantity,
						max_price = EXCLUDED.max_price, reference_price = EXCLUDED.reference_price, updated_sequence = EXCLUDED.updated_sequence
					WHERE instruments.updated_sequence < EXCLUDED.updated_sequence`,
					i.GetSymbol(), i.GetDisplayName(), views.InstrumentStatus(i.GetStatus()), i.GetTickSize(),
					i.GetMinQuantity(), i.GetMaxQuantity(), i.GetMaxPrice(), i.GetReferencePrice(), seq)
			})
		}
	case *pb.Event_AccountOpened:
	case *pb.Event_FundsDeposited:
		entryType = "DEPOSIT"
	case *pb.Event_InventoryDeposited:
		entryType = "INVENTORY_DEPOSIT"
		d := body.InventoryDeposited
		c.position(d.GetAccountId(), d.GetInstrument(), d.GetCostBasis(), 0, seq)
	case *pb.Event_OrderAccepted:
		entryType, orderID = "RESERVE", ref(body.OrderAccepted.GetOrder().GetOrderId())
		c.order(body.OrderAccepted.GetOrder(), at)
	case *pb.Event_OrderRejected:
		c.order(body.OrderRejected.GetOrder(), at)
	case *pb.Event_OrderRested:
	case *pb.Event_TradeExecuted:
		t := body.TradeExecuted
		entryType, tradeID = "TRADE", ref(t.GetTradeId())
		c.order(t.GetMakerOrder(), at)
		c.order(t.GetTakerOrder(), at)
		c.trades = append(c.trades, []any{int64(t.GetTradeId()), seq, t.GetInstrument(), t.GetPrice(), t.GetQuantity(),
			views.Side(t.GetAggressorSide()), int64(t.GetBuyOrderId()), int64(t.GetSellOrderId()),
			t.GetBuyerAccountId(), t.GetSellerAccountId(), t.GetSellerRealizedPnl(), at})
		c.position(t.GetBuyerAccountId(), t.GetInstrument(), t.GetPrice()*t.GetQuantity(), 0, seq)
		c.position(t.GetSellerAccountId(), t.GetInstrument(), -t.GetSellerCostRemoved(), t.GetSellerRealizedPnl(), seq)
	case *pb.Event_OrderClosed:
		entryType, orderID = "RELEASE", ref(body.OrderClosed.GetOrder().GetOrderId())
		c.order(body.OrderClosed.GetOrder(), at)
	case *pb.Event_InstrumentStatusChanged:
		s := body.InstrumentStatusChanged
		c.instruments = append(c.instruments, func(b *pgx.Batch) {
			b.Queue(`UPDATE instruments SET status = $2, updated_sequence = $3 WHERE symbol = $1 AND updated_sequence < $3`,
				s.GetInstrument(), views.InstrumentStatus(s.GetStatus()), seq)
		})
	default:
		return fmt.Errorf("projection: unknown event at %d; the engine is newer than this service", seq)
	}

	for leg, p := range event.GetPostings() {
		c.ledger = append(c.ledger, []any{seq, int32(leg), p.GetAccountId(), p.GetAsset(), views.Bucket(p.GetBucket()),
			p.GetAmount(), entryType, orderID, tradeID, at})
		k := key{p.GetAccountId(), p.GetAsset()}
		b := c.balances[k]
		if b == nil {
			b = &balanceChange{}
			c.balances[k] = b
		}
		if p.GetBucket() == pb.Bucket_BUCKET_RESERVED {
			b.reserved += p.GetAmount()
		} else {
			b.available += p.GetAmount()
		}
		b.sequence = seq
	}
	return nil
}

// Rows are locked in a fixed order so concurrent writers cannot deadlock.
func sorted[V any](m map[key]V) []key {
	return slices.SortedFunc(maps.Keys(m), func(a, b key) int {
		return cmp.Or(cmp.Compare(a.account, b.account), cmp.Compare(a.asset, b.asset))
	})
}

func (c *changes) write(ctx context.Context, tx pgx.Tx) error {
	b := &pgx.Batch{}
	for _, statement := range c.instruments {
		statement(b)
	}
	// Orders first: trades reference them.
	for _, id := range slices.Sorted(maps.Keys(c.orders)) {
		change := c.orders[id]
		o := change.order
		v := views.FromOrder(o)
		b.Queue(`INSERT INTO orders (order_id, account_id, instrument, client_order_id, side, type, time_in_force, limit_price,
				quantity, filled_quantity, remaining_quantity, status, reject_reason, close_reason, created_sequence,
				updated_sequence, created_at, updated_at, expires_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)
			ON CONFLICT (order_id) DO UPDATE SET filled_quantity = EXCLUDED.filled_quantity,
				remaining_quantity = EXCLUDED.remaining_quantity, status = EXCLUDED.status,
				close_reason = EXCLUDED.close_reason, updated_sequence = EXCLUDED.updated_sequence,
				updated_at = EXCLUDED.updated_at
			WHERE orders.updated_sequence < EXCLUDED.updated_sequence`,
			int64(v.OrderID), v.AccountID, v.Instrument, v.ClientOrderID, v.Side, v.Type, v.TimeInForce, v.LimitPrice,
			v.Quantity, v.FilledQuantity, v.RemainingQuantity, v.Status, v.RejectReason, v.CloseReason,
			int64(o.GetCreatedSequence()), int64(o.GetUpdatedSequence()), v.CreatedAt, change.at, v.ExpiresAt)
	}
	// Insert and update separately: a negative delta must not be checked as if
	// it were a new row.
	for _, k := range sorted(c.balances) {
		d := c.balances[k]
		b.Queue(`INSERT INTO balances (account_id, asset) VALUES ($1, $2) ON CONFLICT DO NOTHING`, k.account, k.asset)
		b.Queue(`UPDATE balances SET available = available + $3, reserved = reserved + $4, updated_sequence = $5
			WHERE account_id = $1 AND asset = $2`, k.account, k.asset, d.available, d.reserved, d.sequence)
	}
	for _, k := range sorted(c.positions) {
		d := c.positions[k]
		b.Queue(`INSERT INTO positions (account_id, instrument) VALUES ($1, $2) ON CONFLICT DO NOTHING`, k.account, k.asset)
		b.Queue(`UPDATE positions SET cost_basis = cost_basis + $3, realized_pnl = realized_pnl + $4, updated_sequence = $5
			WHERE account_id = $1 AND instrument = $2`, k.account, k.asset, d.cost, d.realized, d.sequence)
	}
	if b.Len() > 0 {
		if err := tx.SendBatch(ctx, b).Close(); err != nil {
			return err
		}
	}
	// The checkpoint guarantees these rows are new.
	if len(c.trades) > 0 {
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"trades"}, []string{"trade_id", "sequence", "instrument", "price", "quantity",
			"aggressor_side", "buy_order_id", "sell_order_id", "buyer_account_id", "seller_account_id", "seller_realized_pnl",
			"executed_at"}, pgx.CopyFromRows(c.trades)); err != nil {
			return err
		}
	}
	if len(c.ledger) > 0 {
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"ledger_entries"}, []string{"sequence", "leg", "account_id", "asset",
			"bucket", "amount", "entry_type", "order_id", "trade_id", "created_at"}, pgx.CopyFromRows(c.ledger)); err != nil {
			return err
		}
	}
	return nil
}
