//go:build integration

// Projection and migration behaviour against a real PostgreSQL server, with
// hand-made events so that gaps and replays can be produced at will.
package projection_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"matchpoint/apps/api/internal/projection"
	"matchpoint/apps/api/internal/store"
	pb "matchpoint/gen/enginev1"
	"matchpoint/tests/harness"
)

var stack *harness.Stack

func TestMain(m *testing.M) { harness.Run(m, &stack) }

// database creates an empty, migrated database of its own.
func database(t *testing.T, name string) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, stack.DBURL)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, strings.Replace(stack.DBURL, "/postgres?", "/"+name+"?", 1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := store.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

func order(id uint64, status pb.OrderStatus, filled int64, sequence uint64) *pb.Order {
	return &pb.Order{OrderId: id, AccountId: "a", Instrument: "ALPHA", Side: pb.Side_SIDE_BUY,
		Type: pb.OrderType_ORDER_TYPE_LIMIT, TimeInForce: pb.TimeInForce_TIME_IN_FORCE_GTC, LimitPrice: 10,
		Quantity: 5, FilledQuantity: filled, RemainingQuantity: 5 - filled, Status: status,
		CreatedSequence: 1, UpdatedSequence: sequence}
}

func accepted(sequence uint64, engine string) *pb.EventBatch {
	post := func(bucket pb.Bucket, amount int64) *pb.Posting {
		return &pb.Posting{AccountId: "SYSTEM", Asset: "CASH", Bucket: bucket, Amount: amount}
	}
	return &pb.EventBatch{EngineId: engine, TimestampMs: 1_700_000_000_000, Events: []*pb.Event{{
		Sequence: sequence,
		Postings: []*pb.Posting{post(pb.Bucket_BUCKET_AVAILABLE, -50), post(pb.Bucket_BUCKET_RESERVED, 50)},
		Body: &pb.Event_OrderAccepted{OrderAccepted: &pb.OrderAccepted{
			Order: order(1, pb.OrderStatus_ORDER_STATUS_ACCEPTED, 0, sequence)}},
	}}}
}

func closed(sequence uint64, engine string) *pb.EventBatch {
	return &pb.EventBatch{EngineId: engine, TimestampMs: 1_700_000_000_001, Events: []*pb.Event{{
		Sequence: sequence,
		Body: &pb.Event_OrderClosed{OrderClosed: &pb.OrderClosed{
			Order: order(1, pb.OrderStatus_ORDER_STATUS_CANCELLED, 0, sequence)}},
	}}}
}

func state(t *testing.T, db *pgxpool.Pool) (checkpoint int64, status string, entries int, reserved int64) {
	t.Helper()
	err := db.QueryRow(context.Background(), `SELECT
		(SELECT last_sequence FROM engine_checkpoints WHERE name = 'projection'),
		coalesce((SELECT status FROM orders WHERE order_id = 1), ''),
		(SELECT count(*) FROM ledger_entries),
		coalesce((SELECT reserved FROM balances WHERE account_id = 'SYSTEM'), 0)`).
		Scan(&checkpoint, &status, &entries, &reserved)
	if err != nil {
		t.Fatal(err)
	}
	return checkpoint, status, entries, reserved
}

func TestApplyIsExactlyOnceAndRefusesGapsAndForeignHistory(t *testing.T) {
	ctx := context.Background()
	db := database(t, "projection_test")
	consumer := &projection.Consumer{DB: db}

	applied, sequence, err := consumer.Apply(ctx, []*pb.EventBatch{accepted(1, "engine-a")})
	if err != nil || len(applied) != 1 || sequence != 1 {
		t.Fatal(applied, sequence, err)
	}

	// A redelivered batch changes nothing.
	applied, sequence, err = consumer.Apply(ctx, []*pb.EventBatch{accepted(1, "engine-a")})
	if err != nil || len(applied) != 0 || sequence != 1 {
		t.Fatal(applied, sequence, err)
	}
	if checkpoint, status, entries, reserved := state(t, db); checkpoint != 1 || status != "ACCEPTED" || entries != 2 || reserved != 50 {
		t.Fatal(checkpoint, status, entries, reserved)
	}

	// A gap is refused and nothing from the group is kept.
	if _, _, err = consumer.Apply(ctx, []*pb.EventBatch{closed(3, "engine-a")}); !errors.Is(err, projection.ErrGap) {
		t.Fatal(err)
	}
	if _, _, err = consumer.Apply(ctx, []*pb.EventBatch{closed(2, "engine-a"), closed(4, "engine-a")}); !errors.Is(err, projection.ErrGap) {
		t.Fatal(err)
	}
	if checkpoint, status, _, _ := state(t, db); checkpoint != 1 || status != "ACCEPTED" {
		t.Fatal("a failed group must roll back entirely:", checkpoint, status)
	}

	// Another engine's history is never mixed in.
	if _, _, err = consumer.Apply(ctx, []*pb.EventBatch{closed(2, "engine-b")}); !errors.Is(err, projection.ErrDiverged) {
		t.Fatal(err)
	}

	// Newer state wins, and replaying the older batch afterwards cannot undo it.
	if _, _, err = consumer.Apply(ctx, []*pb.EventBatch{closed(2, "engine-a")}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = consumer.Apply(ctx, []*pb.EventBatch{accepted(1, "engine-a"), closed(2, "engine-a")}); err != nil {
		t.Fatal(err)
	}
	if checkpoint, status, entries, reserved := state(t, db); checkpoint != 2 || status != "CANCELLED" || entries != 2 || reserved != 50 {
		t.Fatal(checkpoint, status, entries, reserved)
	}
}

func TestMigrationsRollBackAndReapply(t *testing.T) {
	ctx := context.Background()
	db := database(t, "migration_test")

	if again, err := store.Migrate(ctx, db); err != nil || len(again) != 0 {
		t.Fatal("a second run must apply nothing:", again, err)
	}
	files, err := filepath.Glob("../../../../database/migrations/*.down.sql")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	slices.Sort(files)
	slices.Reverse(files)
	for _, file := range files {
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, string(body), pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(file, err)
		}
	}
	var tables int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'schema_migrations'`).Scan(&tables); err != nil || tables != 0 {
		t.Fatal("tables left behind:", tables, err)
	}
	if _, err := db.Exec(ctx, `TRUNCATE schema_migrations`); err != nil {
		t.Fatal(err)
	}
	if applied, err := store.Migrate(ctx, db); err != nil || len(applied) != len(files) {
		t.Fatal(applied, err)
	}

	// An applied migration that changed on disk stops the start-up.
	if _, err := db.Exec(ctx, `UPDATE schema_migrations SET checksum = 'tampered'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Migrate(ctx, db); err == nil || !strings.Contains(err.Error(), "modified") {
		t.Fatal(err)
	}
}
