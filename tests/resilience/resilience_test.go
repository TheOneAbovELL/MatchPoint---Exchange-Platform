// Resilience tests: crashes, outages and corruption against real processes.
//
// Each test states the expected behaviour in its comment and records what was
// observed with t.Logf. Run with -v to see the observations.
package resilience

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "matchpoint/tests/harness"

	pb "matchpoint/gen/enginev1"
)

// Each test gets a fresh system: they damage it.
func fresh(t *testing.T) *Stack {
	t.Helper()
	stack, err := Start()
	if err == ErrNotConfigured {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("engine log:\n%s\napi log:\n%s", stack.Logs("engine", 20), stack.Logs("api", 20))
		}
		stack.Stop()
	})
	return stack
}

type recovery struct {
	Succeeded        bool     `json:"succeeded"`
	DurationMicros   int64    `json:"durationMicros"`
	SnapshotSequence uint64   `json:"snapshotSequence"`
	ReplayedEvents   uint64   `json:"replayedEvents"`
	TruncatedBytes   uint64   `json:"truncatedBytes"`
	Warnings         []string `json:"warnings"`
	Failure          string   `json:"failure"`
}

func recoveryReport(t *testing.T, s *Stack) recovery {
	t.Helper()
	var out recovery
	response := s.Must(t, Request{Method: "GET", Path: "/api/v1/admin/engine/recovery", Token: s.Admin(t)}, 200)
	if err := response.JSON(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func tradeCount(t *testing.T, trader *Trader) int {
	t.Helper()
	var out struct {
		Items []json.RawMessage `json:"items"`
	}
	trader.Get(t, "/api/v1/trades?limit=200", &out)
	return len(out.Items)
}

// Expected: a killed engine loses no acknowledged command; clients that got no
// answer retry with the same key and nothing executes twice.
func TestEngineKilledUnderLoad(t *testing.T) {
	s := fresh(t)
	maker, taker := s.Register(t), s.Register(t)
	for i := 0; i < 40; i++ {
		maker.Limit(t, "ALPHA", "SELL", 10_000, 10)
	}

	type attempt struct {
		key       string
		confirmed bool
	}
	var mu sync.Mutex
	var attempts []*attempt
	var stop atomic.Bool
	var confirmations atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; !stop.Load() && n < 90; n++ {
				a := &attempt{key: fmt.Sprintf("load-%d-%d", w, n)}
				mu.Lock()
				attempts = append(attempts, a)
				mu.Unlock()
				r, err := s.Do(Request{Method: "POST", Path: "/api/v1/orders", Token: taker.Token, Key: a.key,
					Body: Order("ALPHA", "BUY", 10_000, 1)})
				a.confirmed = err == nil && (r.Status == 200 || r.Status == 201)
				if a.confirmed {
					confirmations.Add(1)
				}
				if !a.confirmed {
					return // like a client whose request failed
				}
			}
		}()
	}
	// Kill in the middle of the load: workers are still sending.
	Eventually(t, "load is flowing", func() bool { return confirmations.Load() >= 100 })
	s.KillEngine()
	wg.Wait()
	stop.Store(true)

	down, err := s.Do(Request{Method: "POST", Path: "/api/v1/orders", Token: taker.Token, Key: "while-down",
		Body: Order("ALPHA", "BUY", 10_000, 1)})
	if err != nil || down.Status != 503 || down.Code() != "ENGINE_UNAVAILABLE" {
		t.Fatalf("while down: %v %d %s", err, down.Status, down.Body)
	}
	ready, _ := s.Do(Request{Method: "GET", Path: "/readyz"})
	if ready.Status != 503 {
		t.Fatalf("readyz must fail while the engine is down: %d", ready.Status)
	}

	if err := s.StartEngine(); err != nil {
		t.Fatal(err)
	}
	// The API's connection to the engine needs a moment to come back.
	Eventually(t, "API ready again", func() bool {
		r, err := s.Do(Request{Method: "GET", Path: "/readyz"})
		return err == nil && r.Status == 200
	})
	report := recoveryReport(t, s)
	if !report.Succeeded {
		t.Fatalf("%+v", report)
	}
	unconfirmed, wereCommitted := 0, 0
	for _, a := range attempts {
		var out Command
		Eventually(t, "retry is answered", func() bool {
			r, err := s.Do(Request{Method: "POST", Path: "/api/v1/orders", Token: taker.Token, Key: a.key,
				Body: Order("ALPHA", "BUY", 10_000, 1)})
			return err == nil && (r.Status == 200 || r.Status == 201) && r.JSON(&out) == nil
		})
		if a.confirmed && !out.Duplicate {
			t.Fatalf("%s was acknowledged before the crash but is gone", a.key)
		}
		if !a.confirmed {
			unconfirmed++
			if out.Duplicate {
				wereCommitted++
			}
		}
	}
	s.Reconcile(t)
	bought := Position(taker.State(t), "ALPHA").Available - 500
	if int(bought) != len(attempts) {
		t.Fatalf("%d distinct requests bought %d units", len(attempts), bought)
	}
	t.Logf("observed: %d requests, %d unanswered (%d of them had already committed), recovery %dus, %d events replayed; exactly %d units bought",
		len(attempts), unconfirmed, wereCommitted, report.DurationMicros, report.ReplayedEvents, bought)
}

// Expected: the engine dies after the batch is durable but before answering.
// The client sees an unknown outcome; after restart the trade exists exactly
// once and the retry returns it.
func TestCrashAfterCommitBeforeResponse(t *testing.T) {
	for _, point := range []string{"after_wal_append", "after_apply", "before_wal_append", "mid_wal_append"} {
		t.Run(point, func(t *testing.T) {
			s := fresh(t)
			maker, taker := s.Register(t), s.Register(t)
			maker.Limit(t, "ALPHA", "SELL", 10_000, 5)
			committed := point == "after_wal_append" || point == "after_apply"

			s.StopEngine()
			s.EngineEnv = []string{"MP_FAULT_POINT=" + point}
			if err := s.StartEngine(); err != nil {
				t.Fatal(err)
			}
			// Until the API has reconnected it would answer 503 by itself and the
			// order would never reach the engine, so nothing would be tested.
			Eventually(t, "API connected to the engine", func() bool {
				r, err := s.Do(Request{Method: "GET", Path: "/readyz"})
				return err == nil && r.Status == 200
			})
			response, err := s.Do(Request{Method: "POST", Path: "/api/v1/orders", Token: taker.Token, Key: "crash",
				Body: Order("ALPHA", "BUY", 10_000, 3)})
			if err != nil || response.Status != 503 || response.Code() != "ENGINE_UNAVAILABLE" {
				t.Fatalf("%v %d %s (is MP_ENGINE_BIN a fault injection build?)", err, response.Status, response.Body)
			}
			if code, err := s.WaitExit("engine", 10*time.Second); err != nil || code != 137 {
				t.Fatalf("exit %d %v", code, err)
			}

			s.EngineEnv = nil
			if err := s.StartEngine(); err != nil {
				t.Fatal(err)
			}
			Eventually(t, "API ready again", func() bool {
				r, err := s.Do(Request{Method: "GET", Path: "/readyz"})
				return err == nil && r.Status == 200
			})
			report := recoveryReport(t, s)
			var retry Command
			Eventually(t, "retry", func() bool {
				r, err := s.Do(Request{Method: "POST", Path: "/api/v1/orders", Token: taker.Token, Key: "crash",
					Body: Order("ALPHA", "BUY", 10_000, 3)})
				return err == nil && (r.Status == 200 || r.Status == 201) && r.JSON(&retry) == nil
			})
			if retry.Duplicate != committed {
				t.Fatalf("duplicate=%v, committed before crash=%v", retry.Duplicate, committed)
			}
			s.Reconcile(t)
			if got := Position(taker.State(t), "ALPHA").Available; got != 503 {
				t.Fatalf("holding %d, want 503", got)
			}
			if n := tradeCount(t, taker); n != 1 {
				t.Fatalf("%d trades, want exactly 1", n)
			}
			t.Logf("observed: client got 503; command in log=%v; torn bytes discarded=%d; one trade after retry", committed, report.TruncatedBytes)
		})
	}
}

// Expected: with the database down, authenticated requests fail with 503 and
// readiness fails; the engine keeps working. When it returns, the projection
// catches up from its checkpoint with nothing lost or applied twice.
func TestDatabaseOutage(t *testing.T) {
	s := fresh(t)
	maker, taker := s.Register(t), s.Register(t)
	maker.Limit(t, "ALPHA", "SELL", 10_000, 100)
	before := s.Reconcile(t)

	if err := s.StopPostgres(); err != nil {
		t.Fatal(err)
	}
	response, err := s.Do(Request{Method: "GET", Path: "/api/v1/orders", Token: taker.Token})
	if err != nil || response.Status != 503 {
		t.Fatalf("%v %d %s", err, response.Status, response.Body)
	}
	if ready, _ := s.Do(Request{Method: "GET", Path: "/readyz"}); ready.Status != 503 {
		t.Fatalf("readyz: %d", ready.Status)
	}
	// Commands reaching the engine while the projection cannot follow.
	client, ctx, done, err := s.Engine()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	for i := 0; i < 50; i++ {
		_, err := client.SubmitOrder(ctx, &pb.SubmitOrderRequest{AccountId: taker.Account, IdempotencyKey: fmt.Sprintf("outage-%d", i),
			Instrument: "ALPHA", Side: pb.Side_SIDE_BUY, Type: pb.OrderType_ORDER_TYPE_LIMIT, LimitPrice: 10_000, Quantity: 1})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s.StartPostgres(); err != nil {
		t.Fatal(err)
	}
	after := s.Reconcile(t)
	if after.ProjectionSequence <= before.ProjectionSequence || tradeCount(t, taker) != 50 {
		t.Fatalf("projection %d -> %d, trades %d", before.ProjectionSequence, after.ProjectionSequence, tradeCount(t, taker))
	}
	t.Logf("observed: 503 during outage; projection caught up from event %d to %d; 50 trades, reconciled",
		before.ProjectionSequence, after.ProjectionSequence)
}

// Expected: losing Redis changes nothing about trading; rate limiting moves to
// memory and readiness stays green with a note.
func TestRedisOutage(t *testing.T) {
	s := fresh(t)
	maker, taker := s.Register(t), s.Register(t)
	s.KillRedis()
	maker.Limit(t, "ALPHA", "SELL", 10_000, 1)
	if got := taker.Limit(t, "ALPHA", "BUY", 10_000, 1); got.Order.Status != "FILLED" {
		t.Fatalf("%+v", got.Order)
	}
	s.Register(t)
	ready := s.Must(t, Request{Method: "GET", Path: "/readyz"}, 200)
	s.Reconcile(t)
	if err := s.StartRedis(); err != nil {
		t.Fatal(err)
	}
	t.Logf("observed: orders matched and reconciled without Redis; readyz=%s", ready.Body)
}

// Expected: a restarted API resumes the projection exactly after its
// checkpoint, including events committed while it was gone.
func TestAPIKilledAndRestarted(t *testing.T) {
	s := fresh(t)
	maker, taker := s.Register(t), s.Register(t)
	maker.Limit(t, "ALPHA", "SELL", 10_000, 100)
	s.KillAPI()
	client, ctx, done, err := s.Engine()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	for i := 0; i < 30; i++ {
		_, err := client.SubmitOrder(ctx, &pb.SubmitOrderRequest{AccountId: taker.Account, IdempotencyKey: fmt.Sprintf("gone-%d", i),
			Instrument: "ALPHA", Side: pb.Side_SIDE_BUY, Type: pb.OrderType_ORDER_TYPE_LIMIT, LimitPrice: 10_000, Quantity: 1})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s.StartAPI(); err != nil {
		t.Fatal(err)
	}
	report := s.Reconcile(t)
	if tradeCount(t, taker) != 30 {
		t.Fatalf("trades %d", tradeCount(t, taker))
	}
	// A second restart must not apply anything again.
	s.StopAPI()
	if err := s.StartAPI(); err != nil {
		t.Fatal(err)
	}
	if again := s.Reconcile(t); again.ProjectionSequence != report.ProjectionSequence || tradeCount(t, taker) != 30 {
		t.Fatalf("%+v", again)
	}
	t.Logf("observed: 30 trades made while the API was down appear once; projection at %d", report.ProjectionSequence)
}

// Expected: WebSocket clients are told the engine is gone, then to resync; the
// snapshot they then get reflects the recovered book.
func TestWebSocketAcrossEngineRestart(t *testing.T) {
	s := fresh(t)
	maker := s.Register(t)
	socket := maker.Socket(t)
	socket.Send(t, map[string]string{"op": "subscribe", "channel": "orderbook", "instrument": "ALPHA"})
	socket.Next(t, "orderbook.snapshot")
	maker.Limit(t, "ALPHA", "SELL", 10_100, 7)
	last := socket.Next(t, "orderbook.delta")

	s.KillEngine()
	socket.State(t, "engine_unavailable")
	if err := s.StartEngine(); err != nil {
		t.Fatal(err)
	}
	socket.State(t, "resync")
	socket.Send(t, map[string]string{"op": "resync", "instrument": "ALPHA"})
	snapshot := socket.Next(t, "orderbook.snapshot")
	var book BookView
	_ = json.Unmarshal(snapshot.Payload, &book)
	if snapshot.BookSequence != last.BookSequence || len(book.Asks) != 1 || book.Asks[0].Quantity != 7 {
		t.Fatalf("%d %+v", snapshot.BookSequence, book.Asks)
	}
	maker.Limit(t, "ALPHA", "SELL", 10_200, 1)
	if next := socket.Next(t, "orderbook.delta"); next.BookSequence != last.BookSequence+1 {
		t.Fatalf("delta stream did not resume contiguously: %d", next.BookSequence)
	}
	t.Logf("observed: engine_unavailable, then resync; recovered book identical; deltas contiguous from %d", last.BookSequence)
}

func populate(t *testing.T, s *Stack) (*Trader, *Trader) {
	t.Helper()
	maker, taker := s.Register(t), s.Register(t)
	for i := 0; i < 60; i++ {
		maker.Limit(t, "ALPHA", "SELL", 10_000+int64(i%5), 3)
		taker.Limit(t, "ALPHA", "BUY", 10_000+int64(i%3), 2)
	}
	return maker, taker
}

func flip(t *testing.T, path string, offset int64) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if offset < 0 {
		offset += int64(len(data))
	}
	data[offset] ^= 0x5a
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Expected: a corrupted committed record makes the engine refuse to trade and
// say why. It is never skipped, and the file is left as it was.
func TestCorruptedLogFailsClosed(t *testing.T) {
	s := fresh(t)
	_, taker := populate(t, s)
	s.KillEngine()
	wal := filepath.Join(s.EngineData, "wal.log")
	flip(t, wal, 700)
	damaged, _ := os.ReadFile(wal)
	if err := s.SpawnEngine(); err != nil {
		t.Fatal(err)
	}
	var status *pb.EngineStatus
	Eventually(t, "engine reports", func() bool {
		var err error
		status, err = s.EngineStatus()
		return err == nil
	})
	if status.GetState() != pb.EngineStatus_STATE_RECOVERY_FAILED || status.GetRecovery().GetFailure() == "" {
		t.Fatalf("%v", status)
	}
	response, err := s.Do(Request{Method: "POST", Path: "/api/v1/orders", Token: taker.Token, Body: Order("ALPHA", "BUY", 10_000, 1)})
	if err != nil || response.Status != 503 {
		t.Fatalf("%v %d %s", err, response.Status, response.Body)
	}
	if ready, _ := s.Do(Request{Method: "GET", Path: "/readyz"}); ready.Status != 503 {
		t.Fatalf("readyz: %d", ready.Status)
	}
	report := recoveryReport(t, s)
	after, _ := os.ReadFile(wal)
	if report.Succeeded || string(after) != string(damaged) {
		t.Fatalf("report %+v; log modified=%v", report, string(after) != string(damaged))
	}
	t.Logf("observed: %q; orders refused with 503; log left untouched", report.Failure)
}

// Expected: damaged snapshots are reported and recovery replays the whole log
// to the same state.
func TestCorruptedSnapshotFallsBackToTheLog(t *testing.T) {
	s := fresh(t)
	maker, _ := populate(t, s)
	before := maker.State(t)
	s.StopEngine() // writes a final snapshot
	snapshots, _ := filepath.Glob(filepath.Join(s.EngineData, "snapshot-*.snap"))
	sort.Strings(snapshots)
	if len(snapshots) == 0 {
		t.Fatal("no snapshots were written")
	}
	for _, path := range snapshots {
		flip(t, path, -1)
	}
	if err := s.StartEngine(); err != nil {
		t.Fatal(err)
	}
	Eventually(t, "API ready again", func() bool {
		r, err := s.Do(Request{Method: "GET", Path: "/readyz"})
		return err == nil && r.Status == 200
	})
	report := recoveryReport(t, s)
	after := maker.State(t)
	if !report.Succeeded || report.SnapshotSequence != 0 || len(report.Warnings) != len(snapshots) ||
		fmt.Sprint(before.Positions, before.CashAvailable) != fmt.Sprint(after.Positions, after.CashAvailable) {
		t.Fatalf("report %+v\nbefore %+v\nafter %+v", report, before, after)
	}
	s.Reconcile(t)
	t.Logf("observed: %d snapshots rejected with warnings; %d events replayed from the log; identical balances", len(snapshots), report.ReplayedEvents)
}

// Expected: if the engine's history is replaced, the projection stops and says
// so instead of mixing two histories.
func TestReplacedEngineDataIsDetected(t *testing.T) {
	s := fresh(t)
	populate(t, s)
	s.Reconcile(t)
	s.StopEngine()
	if err := os.RemoveAll(s.EngineData); err != nil {
		t.Fatal(err)
	}
	if err := s.StartEngine(); err != nil {
		t.Fatal(err)
	}
	admin := s.Admin(t)
	var status struct {
		Projection struct {
			Error string `json:"error"`
		} `json:"projection"`
	}
	Eventually(t, "divergence reported", func() bool {
		r, err := s.Do(Request{Method: "GET", Path: "/api/v1/admin/engine/status", Token: admin})
		return err == nil && r.Status == 200 && r.JSON(&status) == nil &&
			strings.Contains(status.Projection.Error, "does not match")
	})
	t.Logf("observed: %s", status.Projection.Error)
}
