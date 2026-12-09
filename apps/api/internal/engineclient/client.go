// Package engineclient talks to the matching engine over gRPC.
package engineclient

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"matchpoint/apps/api/internal/httpx"
	pb "matchpoint/gen/enginev1"
)

// Observer receives the duration and outcome of every unary call.
type Observer func(method string, duration time.Duration, err error)

// Client is the engine stub with authentication and deadlines applied.
type Client struct {
	pb.MatchingEngineClient
	conn *grpc.ClientConn
}

const tokenHeader = "x-engine-token"

// Dial creates a lazily connecting client. timeout bounds every unary call.
func Dial(address, token string, timeout time.Duration, observe Observer) (*Client, error) {
	unary := func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn,
		invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		ctx = metadata.AppendToOutgoingContext(ctx, tokenHeader, token)
		start := time.Now()
		err := invoker(ctx, method, req, reply, cc, opts...)
		if observe != nil {
			observe(method, time.Since(start), err)
		}
		return err
	}
	stream := func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string,
		streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		return streamer(metadata.AppendToOutgoingContext(ctx, tokenHeader, token), desc, cc, method, opts...)
	}
	// Reconnect quickly after an engine restart instead of backing off for
	// minutes.
	reconnect := backoff.DefaultConfig
	reconnect.BaseDelay = 100 * time.Millisecond
	reconnect.MaxDelay = time.Second
	conn, err := grpc.NewClient(address,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: reconnect, MinConnectTimeout: 2 * time.Second}),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(32<<20)),
		grpc.WithUnaryInterceptor(unary),
		grpc.WithStreamInterceptor(stream))
	if err != nil {
		return nil, err
	}
	return &Client{MatchingEngineClient: pb.NewMatchingEngineClient(conn), conn: conn}, nil
}

// Close releases the connection.
func (c *Client) Close() error { return c.conn.Close() }

// Ready reports whether the engine answers and has recovered.
func (c *Client) Ready(ctx context.Context) error {
	s, err := c.GetEngineStatus(ctx, &pb.EngineStatusRequest{})
	if err != nil {
		return err
	}
	if s.GetState() != pb.EngineStatus_STATE_READY {
		return errors.New("engine is not ready: " + s.GetFailure())
	}
	return nil
}

// Translate turns a gRPC failure into an API error. notFound is what a missing
// resource means for this call.
func Translate(err error, notFound *httpx.Error) error {
	if err == nil {
		return nil
	}
	s, ok := status.FromError(err)
	if !ok {
		return err
	}
	switch s.Code() {
	case codes.NotFound:
		return notFound
	case codes.InvalidArgument:
		return httpx.ErrInvalidRequest.Msg("%s", s.Message())
	case codes.AlreadyExists:
		return httpx.ErrDuplicateRequest
	case codes.Unavailable, codes.DeadlineExceeded, codes.Canceled, codes.Unauthenticated, codes.ResourceExhausted:
		return httpx.ErrEngineUnavailable
	default:
		return err
	}
}
