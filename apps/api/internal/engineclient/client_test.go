package engineclient

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"matchpoint/apps/api/internal/httpx"
	pb "matchpoint/gen/enginev1"
)

type slowEngine struct {
	pb.UnimplementedMatchingEngineServer
	token chan string
}

func (s *slowEngine) SubmitOrder(ctx context.Context, _ *pb.SubmitOrderRequest) (*pb.CommandResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	s.token <- md.Get(tokenHeader)[0]
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestDeadlineAndTokenAreApplied(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	engine := &slowEngine{token: make(chan string, 1)}
	pb.RegisterMatchingEngineServer(server, engine)
	go func() { _ = server.Serve(listener) }()
	defer server.Stop()

	var observed error
	client, err := Dial(listener.Addr().String(), "s3cret", 200*time.Millisecond, func(_ string, _ time.Duration, err error) { observed = err })
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	start := time.Now()
	_, err = client.SubmitOrder(context.Background(), &pb.SubmitOrderRequest{})
	if time.Since(start) > 2*time.Second || status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("no deadline: %v after %v", err, time.Since(start))
	}
	if got := <-engine.token; got != "s3cret" {
		t.Fatalf("token %q", got)
	}
	if observed == nil {
		t.Fatal("the failure was not observed")
	}
	if !errors.Is(Translate(err, httpx.ErrNotFound), httpx.ErrEngineUnavailable) {
		t.Fatalf("a timeout means the outcome is unknown: %v", Translate(err, httpx.ErrNotFound))
	}
}

func TestTranslation(t *testing.T) {
	cases := map[codes.Code]string{
		codes.NotFound:         "ORDER_NOT_FOUND",
		codes.InvalidArgument:  "INVALID_REQUEST",
		codes.AlreadyExists:    "DUPLICATE_REQUEST",
		codes.Unavailable:      "ENGINE_UNAVAILABLE",
		codes.Canceled:         "ENGINE_UNAVAILABLE",
		codes.Unauthenticated:  "ENGINE_UNAVAILABLE",
		codes.Internal:         "INTERNAL",
		codes.DeadlineExceeded: "ENGINE_UNAVAILABLE",
	}
	for code, want := range cases {
		shown, _ := httpx.AsError(Translate(status.Error(code, "detail"), httpx.ErrOrderNotFound))
		if shown.Code != want {
			t.Errorf("%v: got %s want %s", code, shown.Code, want)
		}
	}
	if Translate(nil, httpx.ErrNotFound) != nil {
		t.Error("nil must stay nil")
	}
}
