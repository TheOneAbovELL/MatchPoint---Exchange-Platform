package websocket

import (
	"context"
	"log/slog"
	"time"

	pb "matchpoint/gen/enginev1"
)

// Feed follows the engine's live event stream for public market data. It is
// separate from the projection so the market keeps updating if the database is
// unavailable.
func (h *Hub) Feed(ctx context.Context, engine pb.MatchingEngineClient) {
	var next uint64 // first sequence not yet published
	var engineID string
	down := false
	for ctx.Err() == nil {
		err := func() error {
			status, err := engine.GetEngineStatus(ctx, &pb.EngineStatusRequest{})
			if err != nil {
				return err
			}
			if status.GetState() != pb.EngineStatus_STATE_READY {
				return context.DeadlineExceeded
			}
			// Resume where publishing stopped; if that history is gone, start at
			// the head and tell clients to take new snapshots.
			resync := engineID != "" && (engineID != status.GetEngineId() || status.GetLastSequence()+1 < next)
			if next == 0 || resync {
				next = status.GetLastSequence() + 1
			}
			engineID = status.GetEngineId()
			stream, err := engine.SubscribeEvents(ctx, &pb.SubscribeEventsRequest{FromSequence: next})
			if err != nil {
				return err
			}
			if down || resync {
				h.Broadcast("resync", next-1)
				down = false
			}
			for {
				batch, err := stream.Recv()
				if err != nil {
					return err
				}
				h.PublishMarket(batch)
				if events := batch.GetEvents(); len(events) > 0 {
					next = events[len(events)-1].GetSequence() + 1
				}
			}
		}()
		if ctx.Err() != nil {
			return
		}
		if !down {
			down = true
			slog.Warn("market feed lost the engine", "error", err)
			h.Broadcast("engine_unavailable", 0)
		}
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
}
