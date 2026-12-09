// Package projection turns the engine's event stream into queryable tables.
//
// The tables and the checkpoint are updated in one transaction, so after any
// interruption the consumer resumes exactly after the last event it applied.
// Events at or before the checkpoint are skipped, a gap is refused, and every
// row update is guarded by sequence number so older data never replaces newer.
package projection

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	pb "matchpoint/gen/enginev1"
)

const (
	checkpointName  = "projection"
	maxBatchesPerTx = 200
)

// ErrGap means the next event is not the one after the checkpoint.
var ErrGap = errors.New("projection: gap in the event stream")

// ErrDiverged means the engine's history is not the one that was projected,
// for example because its data volume was replaced. It needs an operator.
var ErrDiverged = errors.New("projection: the engine history does not match the database")

// Status is a snapshot of consumer health.
type Status struct {
	LastSequence uint64    `json:"lastSequence"`
	Error        string    `json:"error,omitempty"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// Consumer keeps the projection up to date.
type Consumer struct {
	DB     *pgxpool.Pool
	Engine pb.MatchingEngineClient
	// OnCommit is told about batches after they are visible in the database.
	OnCommit func(ctx context.Context, batches []*pb.EventBatch)

	mu     sync.Mutex
	status Status
}

// Status returns the current consumer health.
func (c *Consumer) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *Consumer) set(sequence uint64, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sequence > c.status.LastSequence {
		c.status.LastSequence = sequence
	}
	c.status.Error = ""
	if err != nil {
		c.status.Error = err.Error()
	}
	c.status.UpdatedAt = time.Now()
}

// Run consumes until the context ends, reconnecting after failures.
func (c *Consumer) Run(ctx context.Context) {
	lastLogged := ""
	for ctx.Err() == nil {
		err := c.follow(ctx)
		if ctx.Err() != nil {
			return
		}
		c.set(0, err)
		if err != nil && err.Error() != lastLogged {
			slog.Warn("projection interrupted", "error", err)
			lastLogged = err.Error()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (c *Consumer) checkpoint(ctx context.Context) (engineID string, sequence uint64, err error) {
	var last int64
	err = c.DB.QueryRow(ctx,
		`SELECT engine_id, last_sequence FROM engine_checkpoints WHERE name = $1`, checkpointName).Scan(&engineID, &last)
	return engineID, uint64(last), err
}

func (c *Consumer) follow(ctx context.Context) error {
	engineID, last, err := c.checkpoint(ctx)
	if err != nil {
		return err
	}
	status, err := c.Engine.GetEngineStatus(ctx, &pb.EngineStatusRequest{})
	if err != nil {
		return err
	}
	if status.GetState() != pb.EngineStatus_STATE_READY {
		return errors.New("engine is not ready")
	}
	if (engineID != "" && engineID != status.GetEngineId()) || status.GetLastSequence() < last {
		return fmt.Errorf("%w (database at %d of engine %q, engine %q at %d)",
			ErrDiverged, last, engineID, status.GetEngineId(), status.GetLastSequence())
	}
	c.set(last, nil)

	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.Engine.SubscribeEvents(streamCtx, &pb.SubscribeEventsRequest{FromSequence: last + 1})
	if err != nil {
		return err
	}
	incoming := make(chan *pb.EventBatch, maxBatchesPerTx)
	failed := make(chan error, 1)
	go func() {
		defer close(incoming)
		for {
			batch, err := stream.Recv()
			if err != nil {
				failed <- err
				return
			}
			select {
			case incoming <- batch:
			case <-streamCtx.Done():
				failed <- streamCtx.Err()
				return
			}
		}
	}()

	for {
		first, ok := <-incoming
		if !ok {
			if err := <-failed; !errors.Is(err, io.EOF) {
				return err
			}
			return errors.New("engine closed the event stream")
		}
		group := []*pb.EventBatch{first}
	drain:
		for len(group) < maxBatchesPerTx {
			select {
			case next, ok := <-incoming:
				if !ok {
					break drain
				}
				group = append(group, next)
			default:
				break drain
			}
		}
		applied, sequence, err := c.Apply(ctx, group)
		if err != nil {
			return err
		}
		c.set(sequence, nil)
		if c.OnCommit != nil && len(applied) > 0 {
			c.OnCommit(ctx, applied)
		}
	}
}

// Apply projects consecutive batches in one transaction. It returns the batches
// that were new, and the resulting checkpoint.
func (c *Consumer) Apply(ctx context.Context, batches []*pb.EventBatch) ([]*pb.EventBatch, uint64, error) {
	var applied []*pb.EventBatch
	var sequence uint64
	err := pgx.BeginFunc(ctx, c.DB, func(tx pgx.Tx) error {
		applied = applied[:0]
		var engineID string
		var last int64
		// The row lock serialises concurrent consumers.
		if err := tx.QueryRow(ctx,
			`SELECT engine_id, last_sequence FROM engine_checkpoints WHERE name = $1 FOR UPDATE`, checkpointName).
			Scan(&engineID, &last); err != nil {
			return err
		}
		sequence = uint64(last)
		changes := newChanges()
		for _, batch := range batches {
			events := batch.GetEvents()
			if len(events) == 0 || events[len(events)-1].GetSequence() <= sequence {
				continue // already applied
			}
			if engineID == "" {
				engineID = batch.GetEngineId()
			}
			if batch.GetEngineId() != engineID {
				return ErrDiverged
			}
			if events[0].GetSequence() != sequence+1 {
				return fmt.Errorf("%w: expected %d, got %d", ErrGap, sequence+1, events[0].GetSequence())
			}
			for _, event := range events {
				if event.GetSequence() != sequence+1 {
					return fmt.Errorf("%w inside a batch at %d", ErrGap, event.GetSequence())
				}
				if err := changes.add(batch, event); err != nil {
					return err
				}
				sequence = event.GetSequence()
			}
			applied = append(applied, batch)
		}
		if len(applied) == 0 {
			return nil
		}
		if err := changes.write(ctx, tx); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`UPDATE engine_checkpoints SET engine_id = $2, last_sequence = $3, updated_at = now() WHERE name = $1`,
			checkpointName, engineID, int64(sequence))
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	return applied, sequence, nil
}
