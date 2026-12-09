// Package instruments serves instrument configuration and market data, both
// straight from the engine.
package instruments

import (
	"context"
	"net/http"
	"strconv"

	"matchpoint/apps/api/internal/engineclient"
	"matchpoint/apps/api/internal/httpx"
	"matchpoint/apps/api/internal/views"
	pb "matchpoint/gen/enginev1"
)

// Service reads instruments.
type Service struct {
	Engine *engineclient.Client
}

type List struct {
	Items []views.Instrument `json:"items"`
	Meta  httpx.Meta         `json:"meta"`
}

// All returns every instrument with its market summary.
func (s *Service) All(ctx context.Context) (List, error) {
	response, err := s.Engine.ListInstruments(ctx, &pb.ListInstrumentsRequest{})
	if err != nil {
		return List{}, engineclient.Translate(err, httpx.ErrInstrumentNotFound)
	}
	list := List{Items: []views.Instrument{}, Meta: httpx.Meta{Source: "engine", AsOfSequence: response.GetSequence()}}
	for _, summary := range response.GetInstruments() {
		list.Items = append(list.Items, views.FromInstrument(summary))
	}
	return list, nil
}

func (s *Service) list(w http.ResponseWriter, r *http.Request) error {
	list, err := s.All(r.Context())
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, list)
	return nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request) error {
	list, err := s.All(r.Context())
	if err != nil {
		return err
	}
	for _, instrument := range list.Items {
		if instrument.Symbol == r.PathValue("symbol") {
			httpx.JSON(w, http.StatusOK, instrument)
			return nil
		}
	}
	return httpx.ErrInstrumentNotFound
}

func (s *Service) orderBook(w http.ResponseWriter, r *http.Request) error {
	depth := uint64(50)
	if raw := r.URL.Query().Get("depth"); raw != "" {
		parsed, err := strconv.ParseUint(raw, 10, 32)
		if err != nil || parsed < 1 || parsed > 500 {
			return httpx.ErrInvalidRequest.Msg("depth must be between 1 and 500")
		}
		depth = parsed
	}
	book, err := s.Engine.GetOrderBookSnapshot(r.Context(),
		&pb.OrderBookRequest{Instrument: r.PathValue("symbol"), Depth: uint32(depth)})
	if err != nil {
		return engineclient.Translate(err, httpx.ErrInstrumentNotFound)
	}
	httpx.JSON(w, http.StatusOK, views.FromBook(book))
	return nil
}

// Routes lists the instrument endpoints.
func (s *Service) Routes() []httpx.Route {
	errs := []*httpx.Error{httpx.ErrInstrumentNotFound, httpx.ErrEngineUnavailable}
	return []httpx.Route{
		{Method: "GET", Path: "/api/v1/instruments", Tag: "instruments", Summary: "All instruments with market data",
			Access: httpx.User, Response: List{}, Status: http.StatusOK, Errors: []*httpx.Error{httpx.ErrEngineUnavailable}, Handler: s.list},
		{Method: "GET", Path: "/api/v1/instruments/{symbol}", Tag: "instruments", Summary: "One instrument",
			Access: httpx.User, Response: views.Instrument{}, Status: http.StatusOK, Errors: errs, Handler: s.get},
		{Method: "GET", Path: "/api/v1/instruments/{symbol}/orderbook", Tag: "instruments", Summary: "Aggregated depth snapshot",
			Access: httpx.User, Query: []httpx.Query{{Name: "depth", Description: "price levels per side, 1-500, default 50"}},
			Response: views.OrderBook{}, Status: http.StatusOK, Errors: errs, Handler: s.orderBook},
	}
}
