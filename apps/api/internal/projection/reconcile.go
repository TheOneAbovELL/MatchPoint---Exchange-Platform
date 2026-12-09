package projection

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Each query returns one row per violation, described as text.
var checks = []string{
	`SELECT format('ledger does not balance at sequence %s for %s: %s', sequence, asset, sum(amount))
	   FROM ledger_entries GROUP BY sequence, asset HAVING sum(amount) <> 0`,

	`SELECT format('balance %s/%s is %s+%s but the ledger says %s+%s', b.account_id, b.asset, b.available, b.reserved,
	        coalesce(l.available, 0), coalesce(l.reserved, 0))
	   FROM balances b
	   LEFT JOIN (SELECT account_id, asset,
	                     coalesce(sum(amount) FILTER (WHERE bucket = 'AVAILABLE'), 0) AS available,
	                     coalesce(sum(amount) FILTER (WHERE bucket = 'RESERVED'), 0)  AS reserved
	                FROM ledger_entries GROUP BY account_id, asset) l USING (account_id, asset)
	  WHERE b.available <> coalesce(l.available, 0) OR b.reserved <> coalesce(l.reserved, 0)`,

	`SELECT format('order %s says %s filled but its trades total %s', o.order_id, o.filled_quantity, coalesce(t.quantity, 0))
	   FROM orders o
	   LEFT JOIN (SELECT order_id, sum(quantity) AS quantity
	                FROM (SELECT buy_order_id AS order_id, quantity FROM trades
	                      UNION ALL SELECT sell_order_id, quantity FROM trades) legs
	               GROUP BY order_id) t USING (order_id)
	  WHERE o.filled_quantity <> coalesce(t.quantity, 0)`,

	`SELECT format('%s reserves %s %s but open orders require %s', account_id, b.reserved, asset, coalesce(r.required, 0))
	   FROM balances b
	   LEFT JOIN (SELECT account_id,
	                     CASE side WHEN 'BUY' THEN 'CASH' ELSE instrument END AS asset,
	                     sum(CASE side WHEN 'BUY' THEN limit_price * remaining_quantity ELSE remaining_quantity END) AS required
	                FROM orders WHERE status IN ('ACCEPTED', 'PARTIALLY_FILLED') GROUP BY 1, 2) r USING (account_id, asset)
	  WHERE b.account_id <> 'SYSTEM' AND b.reserved <> coalesce(r.required, 0)`,
}

// Reconcile verifies the projection against its own journal. The checks run in
// one snapshot so concurrent projection cannot cause false alarms.
func Reconcile(ctx context.Context, db *pgxpool.Pool) (violations []string, sequence uint64, err error) {
	violations = []string{}
	err = pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var last int64
		if err := tx.QueryRow(ctx, `SELECT last_sequence FROM engine_checkpoints WHERE name = $1`, checkpointName).Scan(&last); err != nil {
			return err
		}
		sequence = uint64(last)
		for i, check := range checks {
			rows, err := tx.Query(ctx, check+" LIMIT 25")
			if err != nil {
				return fmt.Errorf("check %d: %w", i, err)
			}
			found, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return fmt.Errorf("check %d: %w", i, err)
			}
			violations = append(violations, found...)
		}
		return nil
	})
	return violations, sequence, err
}
