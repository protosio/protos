package swarmionlink

import (
	"context"
	"sync"

	libp2phost "github.com/libp2p/go-libp2p/core/host"
	libp2pnetwork "github.com/libp2p/go-libp2p/core/network"
	libp2ppeer "github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/nustiueudinastea/swarmion/transport"
)

const observationQueueSize = 64

// routeTracker is the Link-lifetime route authority. Generations must outlive
// one observation subscription so resubscription cannot revive stale leases.
// It only observes the caller-owned host and never changes a connection.
type routeTracker struct {
	host  libp2phost.Host
	fence *RouteFence

	mu            sync.Mutex
	revision      uint64
	connections   map[transport.PeerID]map[string]transport.RouteKind
	generations   map[transport.PeerID]uint64
	fenceRevision map[transport.PeerID]uint64
	routes        map[transport.PeerID]transport.RouteState
	subscriptions map[*routeSubscription]struct{}
}

type routeSubscription struct {
	tracker *routeTracker

	mu       sync.Mutex
	closed   bool
	terminal error
	events   chan transport.RouteEvent
	done     chan struct{}
}

func newRouteTracker(host libp2phost.Host, fence *RouteFence) *routeTracker {
	tracker := &routeTracker{
		host:          host,
		fence:         fence,
		connections:   make(map[transport.PeerID]map[string]transport.RouteKind),
		generations:   make(map[transport.PeerID]uint64),
		fenceRevision: make(map[transport.PeerID]uint64),
		routes:        make(map[transport.PeerID]transport.RouteState),
		subscriptions: make(map[*routeSubscription]struct{}),
	}

	// Register before scanning. Callbacks and the scan share the tracker mutex
	// and connection IDs, so connection changes cannot be lost or counted twice.
	host.Network().Notify(tracker)
	tracker.mu.Lock()
	for _, connection := range host.Network().Conns() {
		tracker.addConnectionLocked(connection)
	}
	tracker.mu.Unlock()
	return tracker
}

func (t *routeTracker) subscribe() (transport.RouteSnapshot, transport.RouteSubscription, error) {
	if t == nil || t.host == nil {
		return transport.RouteSnapshot{}, nil, transport.NewError(
			transport.ErrorCodeClosedLink,
			"subscribe routes",
			transport.ErrClosedLink,
		)
	}
	sub := &routeSubscription{
		tracker: t,
		events:  make(chan transport.RouteEvent, observationQueueSize),
		done:    make(chan struct{}),
	}
	t.mu.Lock()
	snapshot := t.snapshotLocked()
	t.subscriptions[sub] = struct{}{}
	t.mu.Unlock()
	return snapshot, sub, nil
}

func (t *routeTracker) Listen(libp2pnetwork.Network, ma.Multiaddr) {}

func (t *routeTracker) ListenClose(libp2pnetwork.Network, ma.Multiaddr) {}

func (t *routeTracker) Connected(_ libp2pnetwork.Network, connection libp2pnetwork.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.addConnectionLocked(connection)
}

func (t *routeTracker) Disconnected(_ libp2pnetwork.Network, connection libp2pnetwork.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.removeConnectionLocked(connection)
}

func (t *routeTracker) addConnectionLocked(connection libp2pnetwork.Conn) {
	if connection == nil || connection.IsClosed() {
		return
	}
	if t.fence != nil && t.fence.IsPeerFenced(connection.RemotePeer()) {
		return
	}
	kind := transport.RouteKindDirect
	if connection.Stat().Limited {
		kind = transport.RouteKindRelayed
	}
	t.addRouteLocked(transport.PeerID(connection.RemotePeer().String()), connection.ID(), kind)
}

// setPeerFenced changes only the borrowed Link projection. The application
// separately closes physical connections after fencing; late disconnect
// callbacks are therefore harmless no-ops.
func (t *routeTracker) setPeerFencedRevision(peerID libp2ppeer.ID, revision uint64, fenced bool) {
	if t == nil || t.host == nil || peerID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	transportPeer := transport.PeerID(peerID.String())
	if revision < t.fenceRevision[transportPeer] {
		return
	}
	t.fenceRevision[transportPeer] = revision
	if fenced {
		connections := t.connections[transportPeer]
		if len(connections) == 0 {
			return
		}
		route := t.routes[transportPeer]
		delete(t.connections, transportPeer)
		delete(t.routes, transportPeer)
		t.revision++
		t.emitLocked(transport.RouteEvent{Revision: t.revision, Peer: transportPeer, Reachable: false, Route: route})
		return
	}
	for _, connection := range t.host.Network().ConnsToPeer(peerID) {
		t.addConnectionLocked(connection)
	}
}

func (t *routeTracker) hasPeerRoute(peerID libp2ppeer.ID) bool {
	if t == nil || peerID == "" {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.connections[transport.PeerID(peerID.String())]) > 0
}

func (t *routeTracker) reconcileFences() {
	if t == nil || t.host == nil {
		return
	}
	peers := make(map[libp2ppeer.ID]struct{})
	for _, connection := range t.host.Network().Conns() {
		if connection != nil {
			peers[connection.RemotePeer()] = struct{}{}
		}
	}
	for peerID := range peers {
		blocked, revision := false, uint64(0)
		if t.fence != nil {
			blocked, revision = t.fence.trackerState(peerID)
		}
		t.setPeerFencedRevision(peerID, revision, blocked)
	}
}

func (t *routeTracker) addRouteLocked(
	peerID transport.PeerID,
	connectionID string,
	kind transport.RouteKind,
) {
	connections := t.connections[peerID]
	wasReachable := len(connections) > 0
	if connections == nil {
		connections = make(map[string]transport.RouteKind)
		t.connections[peerID] = connections
	}
	if _, exists := connections[connectionID]; exists {
		return
	}
	connections[connectionID] = kind
	preferred := preferredRouteKind(connections)
	if wasReachable {
		current := t.routes[peerID]
		if current.Kind == preferred {
			return
		}
		current.Kind = preferred
		t.routes[peerID] = current
		t.revision++
		t.emitLocked(transport.RouteEvent{
			Revision: t.revision, Peer: peerID, Reachable: true, Route: current,
		})
		return
	}

	t.generations[peerID]++
	route := transport.RouteState{
		Peer: peerID, Generation: t.generations[peerID], Kind: preferred,
	}
	t.routes[peerID] = route
	t.revision++
	t.emitLocked(transport.RouteEvent{
		Revision:  t.revision,
		Peer:      peerID,
		Reachable: true,
		Route:     route,
	})
}

func (t *routeTracker) removeConnectionLocked(connection libp2pnetwork.Conn) {
	if connection == nil {
		return
	}
	t.removeRouteLocked(transport.PeerID(connection.RemotePeer().String()), connection.ID())
}

func (t *routeTracker) removeRouteLocked(peerID transport.PeerID, connectionID string) {
	connections := t.connections[peerID]
	if _, exists := connections[connectionID]; !exists {
		return
	}
	delete(connections, connectionID)
	if len(connections) > 0 {
		current := t.routes[peerID]
		preferred := preferredRouteKind(connections)
		if current.Kind != preferred {
			current.Kind = preferred
			t.routes[peerID] = current
			t.revision++
			t.emitLocked(transport.RouteEvent{
				Revision: t.revision, Peer: peerID, Reachable: true, Route: current,
			})
		}
		return
	}
	delete(t.connections, peerID)
	route := t.routes[peerID]
	delete(t.routes, peerID)
	t.revision++
	t.emitLocked(transport.RouteEvent{
		Revision:  t.revision,
		Peer:      peerID,
		Reachable: false,
		Route:     route,
	})
}

func preferredRouteKind(connections map[string]transport.RouteKind) transport.RouteKind {
	for _, kind := range connections {
		if kind == transport.RouteKindDirect {
			return transport.RouteKindDirect
		}
	}
	for _, kind := range connections {
		if kind == transport.RouteKindRelayed {
			return transport.RouteKindRelayed
		}
	}
	return transport.RouteKindDirect
}

func (t *routeTracker) emitLocked(event transport.RouteEvent) {
	for sub := range t.subscriptions {
		if sub.enqueue(event) {
			continue
		}
		delete(t.subscriptions, sub)
	}
}

func (t *routeTracker) snapshotLocked() transport.RouteSnapshot {
	routes := make(map[transport.PeerID]transport.RouteState, len(t.routes))
	for peerID, route := range t.routes {
		routes[peerID] = route
	}
	return transport.RouteSnapshot{Revision: t.revision, Routes: routes}
}

func (t *routeTracker) unsubscribe(sub *routeSubscription, err error) {
	if t == nil || sub == nil {
		return
	}
	t.mu.Lock()
	delete(t.subscriptions, sub)
	sub.fail(err)
	t.mu.Unlock()
}

func (s *routeSubscription) enqueue(event transport.RouteEvent) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	select {
	case s.events <- event:
		return true
	default:
		s.failLocked(transport.NewError(
			transport.ErrorCodeObservationOverflow,
			"observe routes",
			transport.ErrObservationOverflow,
		))
		return false
	}
}

func (s *routeSubscription) Next(ctx context.Context) (transport.RouteEvent, error) {
	if err := s.terminalError(); err != nil {
		return transport.RouteEvent{}, err
	}
	select {
	case event := <-s.events:
		if err := s.terminalError(); err != nil {
			return transport.RouteEvent{}, err
		}
		return event, nil
	case <-s.done:
		return transport.RouteEvent{}, s.terminalError()
	case <-ctx.Done():
		return transport.RouteEvent{}, ctx.Err()
	}
}

func (s *routeSubscription) Close(_ context.Context) error {
	if s == nil {
		return nil
	}
	closedErr := transport.NewError(
		transport.ErrorCodeClosedLink,
		"observe routes",
		transport.ErrClosedLink,
	)
	if s.tracker != nil {
		s.tracker.unsubscribe(s, closedErr)
	} else {
		s.fail(closedErr)
	}
	return nil
}

func (s *routeSubscription) terminalError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminal
}

func (s *routeSubscription) fail(err error) {
	s.mu.Lock()
	s.failLocked(err)
	s.mu.Unlock()
}

func (s *routeSubscription) failLocked(err error) {
	if s.closed {
		return
	}
	s.closed = true
	s.terminal = err
	close(s.done)
}

var (
	_ libp2pnetwork.Notifiee       = (*routeTracker)(nil)
	_ transport.RouteSubscription = (*routeSubscription)(nil)
)
