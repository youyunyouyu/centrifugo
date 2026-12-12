package rawdevice

import (
	"sync"
	"testing"
	"time"

	"github.com/centrifugal/centrifugo/v6/internal/monitorprovider"
	"github.com/stretchr/testify/require"
)

func TestMonitorSummary_Empty(t *testing.T) {
	mgr := newManager(testConfig())
	s := mgr.MonitorSummary()
	require.EqualValues(t, 0, s.TotalConnections)
	require.EqualValues(t, 0, s.AuthenticatedDevices)
	require.EqualValues(t, 0, s.Authenticating)
	require.EqualValues(t, 0, s.AuthFailureTotal)
}

func TestMonitorSummary_AfterAuthFlow(t *testing.T) {
	cfg := testConfig()
	mgr := newManager(cfg)
	require.True(t, mgr.reserve())

	sub := &fakeSubscriber{}
	pub := &fakePublisher{}
	c := newUnitConnection(cfg, mgr, pub, sub)
	c.remoteAddr = "127.0.0.1:12345"
	c.connectedAt = time.Now()
	require.True(t, mgr.add(c))

	s := mgr.MonitorSummary()
	require.EqualValues(t, 1, s.TotalConnections)
	require.EqualValues(t, 0, s.AuthenticatedDevices)
	require.EqualValues(t, 0, s.Authenticating) // still Connected, markAuthenticating not called yet

	// Move to authenticating.
	require.True(t, c.session.markAuthenticating())

	s = mgr.MonitorSummary()
	require.EqualValues(t, 1, s.TotalConnections)
	require.EqualValues(t, 0, s.AuthenticatedDevices)
	require.EqualValues(t, 1, s.Authenticating)

	// Authenticate successfully.
	markTestAuthenticated(c, "dev1")
	_, bound := mgr.bindDevice("dev1", c)
	require.True(t, bound)
	mgr.markAuthenticated(c)

	s = mgr.MonitorSummary()
	require.EqualValues(t, 1, s.TotalConnections)
	require.EqualValues(t, 1, s.AuthenticatedDevices)
	require.EqualValues(t, 0, s.Authenticating)
}

func TestMonitorSummary_AuthFailureCounted(t *testing.T) {
	cfg := testConfig()
	mgr := newManager(cfg)
	require.True(t, mgr.reserve())

	sub := &fakeSubscriber{}
	c := newUnitConnection(cfg, mgr, &fakePublisher{}, sub)
	c.connectedAt = time.Now()
	require.True(t, mgr.add(c))

	mgr.counters.authFailure.Add(5)

	s := mgr.MonitorSummary()
	require.EqualValues(t, 5, s.AuthFailureTotal)

	mgr.remove(c)
}

func TestListConnections_Empty(t *testing.T) {
	mgr := newManager(testConfig())
	snapshots := mgr.ListConnections()
	require.Empty(t, snapshots)
}

func TestListConnections_ReturnsSnapshots(t *testing.T) {
	cfg := testConfig()
	mgr := newManager(cfg)
	require.True(t, mgr.reserve())

	sub := &fakeSubscriber{}
	pub := &fakePublisher{}
	c := newUnitConnection(cfg, mgr, pub, sub)
	c.remoteAddr = "1.2.3.4:5678"
	c.connectedAt = time.Now()
	require.True(t, mgr.add(c))

	snapshots := mgr.ListConnections()
	require.Len(t, snapshots, 1)
	snap := snapshots[0]
	require.Equal(t, "cid", snap.ClientID)
	require.Equal(t, "1.2.3.4:5678", snap.RemoteIP)
	require.Equal(t, "connected", snap.State)
	require.Empty(t, snap.DeviceID) // not authenticated yet
	require.False(t, snap.ConnectedAt.IsZero())
	require.GreaterOrEqual(t, snap.Duration, int64(0))

	mgr.remove(c)
}

func TestListConnections_AuthenticatedConnection(t *testing.T) {
	cfg := testConfig()
	mgr := newManager(cfg)
	require.True(t, mgr.reserve())

	sub := &fakeSubscriber{}
	c := newUnitConnection(cfg, mgr, &fakePublisher{}, sub)
	c.remoteAddr = "10.0.0.1:1111"
	c.connectedAt = time.Now()
	require.True(t, mgr.add(c))

	markTestAuthenticated(c, "device-42")
	_, bound := mgr.bindDevice("device-42", c)
	require.True(t, bound)

	snap := mgr.ListConnections()[0]
	require.Equal(t, "device-42", snap.DeviceID)
	require.Equal(t, "authenticated", snap.State)

	mgr.remove(c)
}

func TestListConnections_StatsPopulated(t *testing.T) {
	cfg := testConfig()
	mgr := newManager(cfg)
	require.True(t, mgr.reserve())

	c := newUnitConnection(cfg, mgr, &fakePublisher{}, &fakeSubscriber{})
	c.connectedAt = time.Now()
	require.True(t, mgr.add(c))

	// Manually bump per-connection monitor counters.
	c.recordUpstream(128)
	c.recordUpstream(64)
	c.recordDownstream(256)

	snap := mgr.ListConnections()[0]
	require.EqualValues(t, 2, snap.UpstreamCount)
	require.EqualValues(t, 192, snap.UpstreamBytes)
	require.EqualValues(t, 1, snap.DownstreamCount)
	require.EqualValues(t, 256, snap.DownstreamBytes)
	require.NotNil(t, snap.LastUpstreamAt)
	require.NotNil(t, snap.LastDownstreamAt)

	mgr.remove(c)
}

func TestGetConnection_Found(t *testing.T) {
	cfg := testConfig()
	mgr := newManager(cfg)
	require.True(t, mgr.reserve())

	c := newUnitConnection(cfg, mgr, &fakePublisher{}, &fakeSubscriber{})
	c.connectedAt = time.Now()
	require.True(t, mgr.add(c))

	snap, ok := mgr.GetConnection("cid")
	require.True(t, ok)
	require.Equal(t, "cid", snap.ClientID)

	mgr.remove(c)
}

func TestGetConnection_NotFound(t *testing.T) {
	mgr := newManager(testConfig())
	snap, ok := mgr.GetConnection("nonexistent")
	require.False(t, ok)
	require.Empty(t, snap)
}

func TestGetConnection_RemovedReturnsNotFound(t *testing.T) {
	cfg := testConfig()
	mgr := newManager(cfg)
	require.True(t, mgr.reserve())

	c := newUnitConnection(cfg, mgr, &fakePublisher{}, &fakeSubscriber{})
	c.connectedAt = time.Now()
	require.True(t, mgr.add(c))
	mgr.remove(c)

	_, ok := mgr.GetConnection("cid")
	require.False(t, ok)
}

func TestMonitor_ConcurrentListAndUpdates(t *testing.T) {
	cfg := testConfig()
	mgr := newManager(cfg)
	var wg sync.WaitGroup

	// Seed a couple of connections.
	conns := make([]*connection, 10)
	for i := 0; i < 10; i++ {
		require.True(t, mgr.reserve())
		c := newUnitConnection(cfg, mgr, &fakePublisher{}, &fakeSubscriber{})
		c.id = "cid-" + string(rune('a'+i))
		c.connectedAt = time.Now()
		require.True(t, mgr.add(c))
		conns[i] = c
	}

	// Writers: bump counters on every connection concurrently.
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(c *connection) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				c.recordUpstream(16)
				c.recordDownstream(32)
			}
		}(conns[i])
	}

	// Readers: snapshot summary + list while writers are active.
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = mgr.MonitorSummary()
				list := mgr.ListConnections()
				_ = list
			}
		}()
	}

	wg.Wait()

	// Sanity.
	for _, c := range conns {
		require.GreaterOrEqual(t, c.upstreamCount.Load(), int64(200))
		require.GreaterOrEqual(t, c.upstreamBytes.Load(), int64(200*16))
		require.GreaterOrEqual(t, c.downstreamCount.Load(), int64(200))
		require.GreaterOrEqual(t, c.downstreamBytes.Load(), int64(200*32))
	}
	require.Len(t, mgr.ListConnections(), 10)

	for _, c := range conns {
		mgr.remove(c)
	}
}

// *manager must satisfy monitorprovider.MonitorProvider (implicit interface).
var _ monitorprovider.MonitorProvider = (*manager)(nil)
