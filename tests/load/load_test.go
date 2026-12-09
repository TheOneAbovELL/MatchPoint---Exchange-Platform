// End-to-end load measurements through the whole application on one machine:
// load generator, API, engine, PostgreSQL and Redis all compete for the same
// CPUs. These are not engine numbers; see engine/benchmarks for those.
//
// Runs only with MP_LOAD=1. MP_LOAD_OUT names a file for the Markdown report,
// MP_LOAD_SECONDS sets the sustained phase length.
package load

import (
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	. "matchpoint/tests/harness"
)

type samples struct {
	mu     sync.Mutex
	values []time.Duration
	errors int
}

func (s *samples) add(d time.Duration, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values = append(s.values, d)
	if !ok {
		s.errors++
	}
}

func (s *samples) quantile(q float64) float64 {
	if len(s.values) == 0 {
		return 0
	}
	index := int(q * float64(len(s.values)-1))
	return float64(s.values[index].Microseconds()) / 1000
}

func row(out io.Writer, name string, s *samples, elapsed time.Duration) {
	sort.Slice(s.values, func(i, j int) bool { return s.values[i] < s.values[j] })
	n := len(s.values)
	fmt.Fprintf(out, "| %s | %d | %.0f | %.2f | %.2f | %.2f | %.1f | %.2f%% |\n", name, n, float64(n)/elapsed.Seconds(),
		s.quantile(0.50), s.quantile(0.95), s.quantile(0.99), s.quantile(1), 100*float64(s.errors)/float64(max(n, 1)))
}

func header(out io.Writer, title string) {
	fmt.Fprintf(out, "\n### %s\n\n| Workload | Requests | Per second | p50 ms | p95 ms | p99 ms | max ms | Errors |\n"+
		"|---|---:|---:|---:|---:|---:|---:|---:|\n", title)
}

func TestLoad(t *testing.T) {
	if os.Getenv("MP_LOAD") != "1" {
		t.Skip("set MP_LOAD=1 to run the load measurements")
	}
	stack, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	defer stack.Stop()
	duration := 20 * time.Second
	if raw := os.Getenv("MP_LOAD_SECONDS"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			t.Fatal(err)
		}
		duration = time.Duration(n) * time.Second
	}
	report := &strings.Builder{}
	fmt.Fprintf(report, "## End-to-end results\n\nLoad generator, API, engine, PostgreSQL and Redis on one machine (%d logical CPUs).\n"+
		"Engine durability: fdatasync before every acknowledgement.\n", runtime.NumCPU())

	const clients = 16
	traders := make([]*Trader, clients)
	for i := range traders {
		traders[i] = stack.Register(t)
	}
	timed := func(s *samples, r Request, accept ...int) (Response, bool) {
		start := time.Now()
		response, err := stack.Do(r)
		elapsed := time.Since(start)
		ok := false
		for _, code := range accept {
			ok = ok || (err == nil && response.Status == code)
		}
		s.add(elapsed, ok)
		return response, ok
	}

	header(report, "REST latency, one client")
	{
		submit, start := &samples{}, time.Now()
		for i := 0; i < 500; i++ {
			timed(submit, Request{Method: "POST", Path: "/api/v1/orders", Token: traders[0].Token,
				Body: Order("GAMMA", "BUY", int64(100+i%50), 1)}, 201)
		}
		row(report, "POST /orders (resting)", submit, time.Since(start))
		for _, target := range []struct{ name, path string }{
			{"GET order book (engine)", "/api/v1/instruments/GAMMA/orderbook"},
			{"GET account (engine)", "/api/v1/accounts/" + traders[0].Account},
			{"GET order history (database)", "/api/v1/orders?limit=50"},
		} {
			read, start := &samples{}, time.Now()
			for i := 0; i < 500; i++ {
				timed(read, Request{Method: "GET", Path: target.path, Token: traders[0].Token}, 200)
			}
			row(report, target.name, read, time.Since(start))
		}
	}

	header(report, fmt.Sprintf("Sustained mixed order flow, %d concurrent clients, %s", clients, duration))
	{
		submit, cancel := &samples{}, &samples{}
		deadline := time.Now().Add(duration)
		start := time.Now()
		var wg sync.WaitGroup
		for i, trader := range traders {
			wg.Add(1)
			go func() {
				defer wg.Done()
				random := rand.New(rand.NewPCG(uint64(i), 1))
				var open []uint64
				for time.Now().Before(deadline) {
					if len(open) > 20 || (len(open) > 0 && random.IntN(5) == 0) {
						id := open[0]
						open = open[1:]
						timed(cancel, Request{Method: "POST", Path: fmt.Sprintf("/api/v1/orders/%d/cancel", id), Token: trader.Token}, 200, 409)
						continue
					}
					side := []string{"BUY", "SELL"}[random.IntN(2)]
					body := Order("ALPHA", side, 10_000+int64(random.IntN(11)-5), 1)
					if random.IntN(5) == 0 {
						body = map[string]any{"instrument": "ALPHA", "side": side, "type": "MARKET", "quantity": 1}
					}
					// 422 is a business rejection (no liquidity, funds), not a fault.
					response, ok := timed(submit, Request{Method: "POST", Path: "/api/v1/orders", Token: trader.Token, Body: body}, 201, 422)
					var c Command
					if ok && response.Status == 201 && response.JSON(&c) == nil &&
						(c.Order.Status == "ACCEPTED" || c.Order.Status == "PARTIALLY_FILLED") {
						open = append(open, c.Order.OrderID)
					}
				}
			}()
		}
		wg.Wait()
		elapsed := time.Since(start)
		row(report, "submit", submit, elapsed)
		row(report, "cancel", cancel, elapsed)
		caught := time.Now()
		stack.Reconcile(t)
		fmt.Fprintf(report, "\nProjection caught up and reconciled %.2f s after the load stopped.\n", time.Since(caught).Seconds())
	}

	{
		const users, perUser, orders = 25, 8, 300
		sockets := make([]*Socket, 0, users*perUser)
		for u := 0; u < users; u++ {
			user := stack.Register(t)
			for c := 0; c < perUser; c++ {
				socket := user.Socket(t)
				socket.Send(t, map[string]string{"op": "subscribe", "channel": "orderbook", "instrument": "DELTA"})
				socket.Next(t, "orderbook.snapshot")
				sockets = append(sockets, socket)
			}
		}
		type arrival struct {
			sequence uint64
			at       time.Time
		}
		arrivals := make([][]arrival, len(sockets))
		var wg sync.WaitGroup
		for i, socket := range sockets {
			wg.Add(1)
			go func() {
				defer wg.Done()
				quiet := time.NewTimer(3 * time.Second)
				for {
					select {
					case m := <-socket.Messages:
						if m.Type == "orderbook.delta" {
							arrivals[i] = append(arrivals[i], arrival{m.Sequence, time.Now()})
							if len(arrivals[i]) == orders {
								return
							}
						}
						quiet.Reset(3 * time.Second)
					case <-quiet.C:
						return
					}
				}
			}()
		}
		sent := map[uint64]time.Time{}
		maker := traders[1]
		start := time.Now()
		for i := 0; i < orders; i++ {
			at := time.Now()
			got := maker.Limit(t, "DELTA", "BUY", int64(100+10*(i%100)), 1)
			sent[got.Sequence] = at
			time.Sleep(10 * time.Millisecond)
		}
		elapsed := time.Since(start)
		wg.Wait()
		fanout := &samples{}
		for _, list := range arrivals {
			for _, a := range list {
				if at, ok := sent[a.sequence]; ok {
					fanout.add(a.at.Sub(at), true)
				}
			}
		}
		fanout.errors = len(sockets)*orders - len(fanout.values) // lost messages
		header(report, fmt.Sprintf("WebSocket fan-out: %d subscribers, %d order book updates", len(sockets), orders))
		row(report, "order sent to delta received", fanout, elapsed)
		fmt.Fprintf(report, "\n\"Errors\" here counts expected deliveries that did not arrive (%d of %d).\n",
			fanout.errors, len(sockets)*orders)
	}

	fmt.Fprint(report, "\n### Resource use (whole run)\n\n| Process | Peak RSS (MiB) | CPU seconds |\n|---|---:|---:|\n")
	for _, name := range []string{"engine", "api"} {
		usage, err := stack.Usage(name)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(report, "| %s | %.1f | %.1f |\n", name, usage.PeakRSSMiB, usage.CPUSeconds)
	}
	status, err := stack.EngineStatus()
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(report, "\n### Inside the engine during the run\n\n| Stage | Samples | p50 µs | p95 µs | p99 µs |\n|---|---:|---:|---:|---:|\n")
	for _, stage := range []struct {
		name string
		l    interface {
			GetCount() uint64
			GetP50Nanos() uint64
			GetP95Nanos() uint64
			GetP99Nanos() uint64
		}
	}{{"matching decision", status.GetMatchingLatency()}, {"log append + fdatasync", status.GetSyncLatency()}, {"whole command", status.GetCommandLatency()}} {
		fmt.Fprintf(report, "| %s | %d | %.1f | %.1f | %.1f |\n", stage.name, stage.l.GetCount(),
			float64(stage.l.GetP50Nanos())/1000, float64(stage.l.GetP95Nanos())/1000, float64(stage.l.GetP99Nanos())/1000)
	}

	t.Log("\n" + report.String())
	if path := os.Getenv("MP_LOAD_OUT"); path != "" {
		if err := os.WriteFile(path, []byte(report.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
