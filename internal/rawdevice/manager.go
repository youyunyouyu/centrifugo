package rawdevice

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/centrifugal/centrifugo/v6/internal/apiproto"
	"github.com/centrifugal/centrifugo/v6/internal/monitorprovider"

	"github.com/centrifugal/centrifuge"
	"github.com/rs/zerolog/log"
)

// publisher publishes messages into the broker. *centrifuge.Node implements it.
type publisher interface {
	Publish(channel string, data []byte, opts ...centrifuge.PublishOption) (centrifuge.PublishResult, error)
}

// subscriber manages broker subscriptions. *brokerDecorator implements it.
type subscriber interface {
	Subscribe(channels ...string) error
	Unsubscribe(channels ...string) error
}

// publicationSink receives broker publications before they are forwarded to
// the node. *manager implements it; tests may wrap it to observe deliveries.
type publicationSink interface {
	Dispatch(channel string, data []byte)
}

// managerCounters collects raw device counters. They are atomic so broker
// callbacks never contend on the manager lock, and are surfaced through stats
// for tests and (in M4) Prometheus.
type managerCounters struct {
	droppedMessages        atomic.Int64
	authSuccess            atomic.Int64
	authFailure            atomic.Int64
	invalidAuthResponses   atomic.Int64
	authTimeouts           atomic.Int64
	replaced               atomic.Int64
	commandsDelivered      atomic.Int64
	commandsDropped        atomic.Int64
	upstreamPublished      atomic.Int64
	publishErrors          atomic.Int64
	aggregatePublished     atomic.Int64
	aggregatePublishErrors atomic.Int64
	subscribeErrors        atomic.Int64
}

// managerStats is a snapshot of managerCounters.
type managerStats struct {
	DroppedMessages        int64
	AuthSuccess            int64
	AuthFailure            int64
	InvalidAuthResponses   int64
	AuthTimeouts           int64
	Replaced               int64
	CommandsDelivered      int64
	CommandsDropped        int64
	UpstreamPublished      int64
	PublishErrors          int64
	AggregatePublished     int64
	AggregatePublishErrors int64
	SubscribeErrors        int64
}

// manager tracks live raw device connections and enforces connection limits.
// byConn indexes every connection for response routing; byDevice only holds
// the currently active (authenticated and not closed) connection per device.
type manager struct {
	cfg Config

	mu              sync.Mutex
	byConn          map[string]*connection
	byDevice        map[string]*connection
	total           int
	unauthenticated int
	stopping        bool

	counters managerCounters
}

func newManager(cfg Config) *manager {
	return &manager{
		cfg:      cfg,
		byConn:   make(map[string]*connection),
		byDevice: make(map[string]*connection),
	}
}

// reserve checks the connection limits and, when they allow, reserves a slot
// for a connection which is about to be accepted. The reservation must be
// released by release on handshake failure or by remove when the connection
// finishes.
func (m *manager) reserve() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping {
		return false
	}
	if m.cfg.MaxConnections > 0 && m.total >= m.cfg.MaxConnections {
		return false
	}
	if m.cfg.MaxUnauthenticatedConnections > 0 && m.unauthenticated >= m.cfg.MaxUnauthenticatedConnections {
		return false
	}
	m.total++
	m.unauthenticated++
	m.updateGaugesLocked()
	return true
}

// release undoes a reservation which never became a connection.
func (m *manager) release() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.total > 0 {
		m.total--
	}
	if m.unauthenticated > 0 {
		m.unauthenticated--
	}
	m.updateGaugesLocked()
}

// updateGaugesLocked mirrors the connection counters into the Prometheus
// gauges. It is called while m.mu is held.
func (m *manager) updateGaugesLocked() {
	metricsSetConnections(m.total, m.unauthenticated)
}

func (m *manager) add(c *connection) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping {
		return false
	}
	if _, ok := m.byConn[c.id]; ok {
		return false
	}
	m.byConn[c.id] = c
	metricsConnectionAccepted()
	return true
}

func (m *manager) get(connectionID string) *connection {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byConn[connectionID]
}

// deviceConnection returns the currently active connection of a device.
func (m *manager) deviceConnection(deviceID string) *connection {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byDevice[deviceID]
}

// bindDevice makes c the active connection of deviceID and returns the
// previous active connection, if any. The binding is refused when c is no
// longer registered or its session is not authenticated, so a connection
// whose cleanup already ran can never resurrect a stale mapping.
func (m *manager) bindDevice(deviceID string, c *connection) (old *connection, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if current, exists := m.byConn[c.id]; !exists || current != c {
		return nil, false
	}
	if c.session.deviceID() != deviceID || !c.session.isAuthenticated() {
		return nil, false
	}
	old = m.byDevice[deviceID]
	if old == c {
		return nil, true
	}
	m.byDevice[deviceID] = c
	return old, true
}

// unbindDeviceLocked removes c from byDevice only when it is still the active
// connection. The pointer comparison is required so an old connection's
// cleanup cannot delete a newer connection of the same device.
func (m *manager) unbindDeviceLocked(c *connection) {
	deviceID := c.session.deviceID()
	if deviceID == "" {
		return
	}
	if current, ok := m.byDevice[deviceID]; ok && current == c {
		delete(m.byDevice, deviceID)
	}
}

func (m *manager) unbindDevice(c *connection) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unbindDeviceLocked(c)
}

// markAuthenticated decreases the unauthenticated counter exactly once per
// connection. It is safe to call after or before remove.
func (m *manager) markAuthenticated(c *connection) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.authMarked {
		return
	}
	c.authMarked = true
	if m.unauthenticated > 0 {
		m.unauthenticated--
	}
	m.updateGaugesLocked()
}

func (m *manager) remove(c *connection) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.removed {
		return
	}
	c.removed = true
	if current, ok := m.byConn[c.id]; ok && current == c {
		delete(m.byConn, c.id)
	}
	m.unbindDeviceLocked(c)
	if !c.authMarked {
		c.authMarked = true
		if m.unauthenticated > 0 {
			m.unauthenticated--
		}
	}
	if m.total > 0 {
		m.total--
	}
	m.updateGaugesLocked()
}

func (m *manager) closeAll(reason closeReason) {
	m.mu.Lock()
	m.stopping = true
	conns := make([]*connection, 0, len(m.byConn))
	for _, c := range m.byConn {
		conns = append(conns, c)
	}
	m.mu.Unlock()
	for _, c := range conns {
		c.close(reason)
	}
}

// waitEmpty waits for every reserved slot and connection cleanup to finish or
// for ctx to expire.
func (m *manager) waitEmpty(ctx context.Context) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		m.mu.Lock()
		count := m.total
		m.mu.Unlock()
		if count == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// connectionCounts returns the current total and unauthenticated connection
// counts. Tests use it; M4 will expose gauges from the same source.
func (m *manager) connectionCounts() (total int, unauthenticated int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.total, m.unauthenticated
}

func (m *manager) stats() managerStats {
	return managerStats{
		DroppedMessages:        m.counters.droppedMessages.Load(),
		AuthSuccess:            m.counters.authSuccess.Load(),
		AuthFailure:            m.counters.authFailure.Load(),
		InvalidAuthResponses:   m.counters.invalidAuthResponses.Load(),
		AuthTimeouts:           m.counters.authTimeouts.Load(),
		Replaced:               m.counters.replaced.Load(),
		CommandsDelivered:      m.counters.commandsDelivered.Load(),
		CommandsDropped:        m.counters.commandsDropped.Load(),
		UpstreamPublished:      m.counters.upstreamPublished.Load(),
		PublishErrors:          m.counters.publishErrors.Load(),
		AggregatePublished:     m.counters.aggregatePublished.Load(),
		AggregatePublishErrors: m.counters.aggregatePublishErrors.Load(),
		SubscribeErrors:        m.counters.subscribeErrors.Load(),
	}
}

// Dispatch is called by the broker decorator for every publication. Response
// channels update the connection authentication state; command channels are
// delivered to the active connection of the matching device. Every other
// channel is ignored.
func (m *manager) Dispatch(channel string, data []byte) {
	if strings.HasPrefix(channel, m.cfg.ConnectionResponsePrefix) {
		m.dispatchAuthResponse(channel, data)
		return
	}
	if deviceID, ok := m.cfg.commandChannelDevice(channel); ok {
		m.dispatchCommand(deviceID, data)
	}
}

func (m *manager) dispatchAuthResponse(channel string, data []byte) {
	log.Debug().
		Str("data", string(data)).
		Str("channel", channel).
		Msg("raw device authentication response received")
	env, err := decodeAuthResponse(data)
	if err != nil {
		m.counters.invalidAuthResponses.Add(1)
		metricsAuthResult("invalid")
		return
	}
	c := m.get(env.ConnectionID)
	if c == nil || channel != m.cfg.responseChannel(env.ConnectionID) {
		m.counters.invalidAuthResponses.Add(1)
		metricsAuthResult("invalid")
		return
	}
	c.handleAuthResponse(env)
}

func (m *manager) dispatchCommand(deviceID string, data []byte) {
	env, err := decodeCommandEnvelope(data)
	if err != nil {
		m.counters.commandsDropped.Add(1)
		metricsDropped("command_invalid")
		return
	}
	if env.DeviceID != "" && env.DeviceID != deviceID {
		m.counters.commandsDropped.Add(1)
		metricsDropped("command_device_mismatch")
		return
	}
	if _, ok := frameTypeForMessageType(env.MessageType); !ok {
		m.counters.commandsDropped.Add(1)
		metricsDropped("command_unsupported_type")
		return
	}
	c := m.deviceConnection(deviceID)
	if c == nil {
		// No local active connection for this device. With a shared broker the
		// device may live on another node, which is not an error here.
		return
	}
	if env.ConnectionID != "" && env.ConnectionID != c.id {
		m.counters.commandsDropped.Add(1)
		metricsDropped("command_connection_mismatch")
		return
	}
	if len(env.Payload) > m.cfg.MaxMessageSize {
		m.counters.commandsDropped.Add(1)
		metricsDropped("command_too_big")
		return
	}
	if c.deliverCommand(env) {
		m.counters.commandsDelivered.Add(1)
		return
	}
	m.counters.commandsDropped.Add(1)
	metricsDropped("command_delivery_failed")
}

// Channels returns a snapshot of the active raw device command channel
// subscriptions local to this node. Each currently-bound device contributes 1
// to its command channel's count, so the value represents the number of live
// raw device connections subscribed to that channel on this node.
//
// Channels is safe for concurrent use and does not require the manager to be
// registered with any particular survey package — it is an exported point of
// integration for any caller that wants to observe raw device command
// channel presence (see survey.ChannelProvider in internal/survey).
func (m *manager) Channels() map[string]uint32 {
	m.mu.Lock()
	defer m.mu.Unlock()

	channels := make(map[string]uint32, len(m.byDevice))
	for deviceID := range m.byDevice {
		channel := m.cfg.commandChannel(deviceID)
		channels[channel]++
	}
	return channels
}

// Presence returns the raw device presence records for the given channel.
// Only devices subscribed to that specific command channel on this node are
// included. The map key is the connection ID (matching the Presence map key
// convention used by the Centrifugo Presence Manager), User is the device ID,
// and Client is the connection ID. ConnInfo/ChanInfo are left empty because
// raw devices do not carry those fields.
//
// Presence is safe for concurrent use. It is an exported point of integration
// that satisfies api.PresenceProvider via implicit interface matching — no
// import of the api package is required from this module.
func (m *manager) Presence(channel string) map[string]*apiproto.ClientInfo {
	m.mu.Lock()
	defer m.mu.Unlock()

	presence := make(map[string]*apiproto.ClientInfo)
	for deviceID, c := range m.byDevice {
		if c == nil {
			continue
		}
		if m.cfg.commandChannel(deviceID) != channel {
			continue
		}
		// Guard against a stale byDevice entry that hasn't yet been cleaned
		// up: only emit records for connections that are still present in
		// byConn and are authenticated.
		if current, ok := m.byConn[c.id]; !ok || current != c {
			continue
		}
		if !c.session.isAuthenticated() {
			continue
		}
		presence[c.id] = &apiproto.ClientInfo{
			User:   deviceID,
			Client: c.id,
		}
	}
	return presence
}

// Disconnect closes raw device connections matching the given user (device ID)
// on this node. If client is non-empty, only the connection with that
// connection ID is closed. Connections whose connection ID appears in
// whitelist are kept untouched. Returns the number of connections actually
// disconnected.
//
// Disconnect satisfies api.DisconnectProvider via implicit interface matching.
func (m *manager) Disconnect(user, client string, whitelist []string) int {
	m.mu.Lock()

	whitelistSet := make(map[string]struct{}, len(whitelist))
	for _, id := range whitelist {
		whitelistSet[id] = struct{}{}
	}

	var toClose []*connection
	for deviceID, c := range m.byDevice {
		if deviceID != user {
			continue
		}
		if c == nil {
			continue
		}
		if client != "" && c.id != client {
			continue
		}
		if _, ok := whitelistSet[c.id]; ok {
			continue
		}
		toClose = append(toClose, c)
	}

	m.mu.Unlock()

	for _, c := range toClose {
		c.close(closeReasonAdminDisconnect)
	}
	return len(toClose)
}

// NodeStats returns the raw device contribution to the per-node info snapshot.
// numClients is every registered connection (including unauthenticated
// handshakes still in progress); numUsers is the count of distinct
// authenticated device IDs bound to this node; numSubs equals numUsers
// because every authenticated device subscribes to exactly one command
// channel; numChannels is the count of distinct command channels with at
// least one live device.
//
// NodeStats satisfies api.NodeStatsProvider via implicit interface matching.
func (m *manager) NodeStats() (numClients, numUsers, numSubs, numChannels uint32) {
	m.mu.Lock()
	defer m.mu.Unlock()

	numClients = uint32(len(m.byConn))
	numUsers = uint32(len(m.byDevice))
	numSubs = numUsers
	numChannels = uint32(len(m.channelsLocked()))
	return numClients, numUsers, numSubs, numChannels
}

// channelsLocked returns the set of active command channels holding at least
// one authenticated device connection. Caller must hold m.mu.
func (m *manager) channelsLocked() map[string]struct{} {
	channels := make(map[string]struct{}, len(m.byDevice))
	for deviceID := range m.byDevice {
		channels[m.cfg.commandChannel(deviceID)] = struct{}{}
	}
	return channels
}

// --- MonitorProvider ---------------------------------------------------------
// *manager satisfies monitorprovider.MonitorProvider via implicit interface
// matching — no import of the admin package required here.

// MonitorSummary returns the dashboard counters for the admin monitor.
//
// TotalConnections: every connection currently registered in byConn (i.e.
//	 every accepted WebSocket handshake, including those still authenticating).
// AuthenticatedDevices: distinct device IDs currently bound (the size of
//	 byDevice — every binding was previously validated so the connection is
//	 registered, not removed, and session authenticated).
// Authenticating: connections whose session state is Authenticating.
// AuthFailureTotal: cumulative auth failures since process start.
func (m *manager) MonitorSummary() monitorprovider.MonitorSummary {
	m.mu.Lock()
	defer m.mu.Unlock()

	var authPending int
	for _, c := range m.byConn {
		if c.session.stateValue() == sessionStateAuthenticating {
			authPending++
		}
	}
	return monitorprovider.MonitorSummary{
		TotalConnections:     int64(len(m.byConn)),
		AuthenticatedDevices: int64(len(m.byDevice)),
		Authenticating:       int64(authPending),
		AuthFailureTotal:     m.counters.authFailure.Load(),
	}
}

// ListConnections returns a snapshot of every currently registered connection.
func (m *manager) ListConnections() []monitorprovider.ConnectionSnapshot {
	m.mu.Lock()
	conns := make([]*connection, 0, len(m.byConn))
	for _, c := range m.byConn {
		conns = append(conns, c)
	}
	m.mu.Unlock()

	now := time.Now()
	snapshots := make([]monitorprovider.ConnectionSnapshot, 0, len(conns))
	for _, c := range conns {
		snapshots = append(snapshots, c.snapshot(now))
	}
	return snapshots
}

// GetConnection returns the snapshot for a single connection, or false if the
// connection is not currently registered.
func (m *manager) GetConnection(connectionID string) (monitorprovider.ConnectionSnapshot, bool) {
	m.mu.Lock()
	c := m.byConn[connectionID]
	m.mu.Unlock()
	if c == nil {
		return monitorprovider.ConnectionSnapshot{}, false
	}
	return c.snapshot(time.Now()), true
}

// snapshot builds the immutable ConnectionSnapshot for c. The connection is
// assumed to be currently registered.
func (c *connection) snapshot(now time.Time) monitorprovider.ConnectionSnapshot {
	snap := monitorprovider.ConnectionSnapshot{
		ClientID:    c.id,
		DeviceID:    c.session.deviceID(),
		State:       c.session.stateValue().String(),
		RemoteIP:    c.remoteAddr,
		ConnectedAt: c.connectedAt,
		Duration:    int64(now.Sub(c.connectedAt).Seconds()),
	}
	if n := c.lastUpstreamAt.Load(); n > 0 {
		t := time.Unix(0, n).UTC()
		snap.LastUpstreamAt = &t
	}
	if n := c.lastDownstreamAt.Load(); n > 0 {
		t := time.Unix(0, n).UTC()
		snap.LastDownstreamAt = &t
	}
	snap.UpstreamCount = c.upstreamCount.Load()
	snap.DownstreamCount = c.downstreamCount.Load()
	snap.UpstreamBytes = c.upstreamBytes.Load()
	snap.DownstreamBytes = c.downstreamBytes.Load()
	return snap
}
