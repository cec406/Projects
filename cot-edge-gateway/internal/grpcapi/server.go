// Package grpcapi serves the generated cotedge.v1.Gateway service.
package grpcapi

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/cec406/Projects/cot-edge-gateway/internal/forwarder"
	"github.com/cec406/Projects/cot-edge-gateway/internal/gateway"
	cotedgev1 "github.com/cec406/Projects/cot-edge-gateway/internal/gen/cotedge/v1"
	"github.com/cec406/Projects/cot-edge-gateway/internal/model"
	"github.com/cec406/Projects/cot-edge-gateway/internal/store"
)

type Server struct {
	cotedgev1.UnimplementedGatewayServer
	store     *store.Store
	forwarder *forwarder.Forwarder
	processor *gateway.Processor
}

func New(s *store.Store, f *forwarder.Forwarder, p *gateway.Processor) *Server {
	return &Server{store: s, forwarder: f, processor: p}
}

func (s *Server) ListEvents(_ context.Context, req *cotedgev1.ListEventsRequest) (*cotedgev1.ListEventsResponse, error) {
	if req.GetState() != "" && req.GetState() != "pending" && req.GetState() != "delivered" {
		return nil, status.Error(codes.InvalidArgument, "state must be pending, delivered, or empty")
	}
	events := s.store.List(store.ListOptions{
		Limit: int(req.GetLimit()),
		State: req.GetState(),
		UID:   req.GetUid(),
	})
	resp := &cotedgev1.ListEventsResponse{Events: make([]*cotedgev1.Event, 0, len(events))}
	for _, e := range events {
		resp.Events = append(resp.Events, toProtoEvent(e))
	}
	return resp, nil
}

func (s *Server) GetEvent(_ context.Context, req *cotedgev1.GetEventRequest) (*cotedgev1.GetEventResponse, error) {
	if req.GetId() == "" {
		return nil, status.Error(codes.InvalidArgument, "id is required")
	}
	event, err := s.store.Get(req.GetId())
	if errors.Is(err, store.ErrNotFound) {
		return nil, status.Error(codes.NotFound, err.Error())
	}
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &cotedgev1.GetEventResponse{Event: toProtoEvent(event)}, nil
}

func (s *Server) WatchEvents(req *cotedgev1.WatchEventsRequest, stream cotedgev1.Gateway_WatchEventsServer) error {
	limit := 0
	if req.GetIncludeRecent() {
		limit = int(req.GetRecentLimit())
		if limit <= 0 {
			limit = 20
		}
	}
	recent, ch, cancel := s.store.SubscribeRecent(64, limit)
	defer cancel()
	for _, e := range recent {
		if err := stream.Send(toProtoEvent(e)); err != nil {
			return err
		}
	}

	for {
		select {
		case <-stream.Context().Done():
			return nil
		case event, ok := <-ch:
			if !ok {
				return nil
			}
			if err := stream.Send(toProtoEvent(event)); err != nil {
				return err
			}
		}
	}
}

func (s *Server) GetHealth(_ context.Context, _ *cotedgev1.GetHealthRequest) (*cotedgev1.GetHealthResponse, error) {
	q := s.store.Stats()
	u := s.forwarder.Stats()
	ingest := s.processor.Stats()
	ready := false
	state := "ready"
	if !q.Durable {
		state = "storage_failure"
	} else if ingest.TerminalError != "" {
		state = "server_failure"
	} else if q.Pending >= q.PendingCapacity {
		state = "queue_full"
	} else if u.Enabled && u.ConsecutiveFailures > 0 {
		state = "degraded_upstream"
	}
	ready = state == "ready" || state == "degraded_upstream"
	resp := &cotedgev1.GetHealthResponse{
		Ready: ready, Status: state, Synthetic: true, Time: timestamppb.New(time.Now().UTC()), TerminalError: ingest.TerminalError,
		Queue: &cotedgev1.QueueHealth{
			Pending: int32(q.Pending), PendingCapacity: int32(q.PendingCapacity),
			Recent: int32(q.Recent), RecentCapacity: int32(q.RecentCapacity),
			AcceptedTotal: q.AcceptedTotal, DuplicateTotal: q.DuplicateTotal,
			ConflictTotal: q.ConflictTotal, DroppedFullTotal: q.DroppedFullTotal,
			AcknowledgedTotal: q.AcknowledgedTotal, LastSequence: q.LastSequence,
			OldestPendingAge: q.OldestPendingAge, Durable: q.Durable, StorageError: q.StorageError,
		},
		Upstream: &cotedgev1.UpstreamHealth{
			Enabled: u.Enabled, Running: u.Running, State: u.State,
			AttemptsTotal: u.AttemptsTotal, DeliveredTotal: u.DeliveredTotal,
			FailuresTotal: u.FailuresTotal, ConsecutiveFailures: u.ConsecutiveFailures,
			LastError: u.LastError, NextBackoff: u.NextBackoff,
		},
	}
	if u.LastAttemptAt != nil {
		resp.Upstream.LastAttemptAt = timestamppb.New(*u.LastAttemptAt)
	}
	if u.LastSuccessAt != nil {
		resp.Upstream.LastSuccessAt = timestamppb.New(*u.LastSuccessAt)
	}
	return resp, nil
}

func toProtoEvent(e model.Event) *cotedgev1.Event {
	return &cotedgev1.Event{
		Id: e.ID, Uid: e.UID, Type: e.Type,
		Time: timestamppb.New(e.Time), Start: timestamppb.New(e.Start), Stale: timestamppb.New(e.Stale),
		Latitude: e.Latitude, Longitude: e.Longitude, Hae: e.HAE,
		ReceivedAt: timestamppb.New(e.ReceivedAt),
		Source:     &cotedgev1.Source{Protocol: e.Source.Protocol, Peer: e.Source.Peer},
		State:      e.State,
	}
}
