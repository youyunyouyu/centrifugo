// Package monitorprovider defines the adapter interface used by the admin web
// UI to read live connection snapshots. It is intentionally self-contained —
// no internal import — so both the rawdevice module (which implements it) and
// the admin module (which consumes it) can import it without creating a
// dependency cycle through the app package.
package monitorprovider

import "time"

// ConnectionSnapshot is an immutable, JSON-safe view of a single raw device
// connection.
type ConnectionSnapshot struct {
	ClientID string `json:"client_id"`
	DeviceID string `json:"device_id,omitempty"`

	// State is the session state string: "connected", "authenticating",
	// "authenticated", "rejected", "closed".
	State    string `json:"state"`
	RemoteIP string `json:"remote_ip"`

	ConnectedAt time.Time `json:"connected_at"`
	Duration    int64     `json:"duration_seconds"`

	LastUpstreamAt   *time.Time `json:"last_upstream_at,omitempty"`
	LastDownstreamAt *time.Time `json:"last_downstream_at,omitempty"`

	UpstreamCount   int64 `json:"upstream_count"`
	DownstreamCount int64 `json:"downstream_count"`

	UpstreamBytes   int64 `json:"upstream_bytes"`
	DownstreamBytes int64 `json:"downstream_bytes"`
}

// MonitorSummary holds the admin dashboard counters.
type MonitorSummary struct {
	TotalConnections     int64 `json:"total_connections"`
	AuthenticatedDevices int64 `json:"authenticated_devices"`
	Authenticating       int64 `json:"authenticating"`
	AuthFailureTotal     int64 `json:"auth_failure_total"`
}

// MonitorProvider is the contract the admin monitor API depends on. A
// concrete implementation lives in the rawdevice package.
type MonitorProvider interface {
	MonitorSummary() MonitorSummary
	ListConnections() []ConnectionSnapshot
	GetConnection(connectionID string) (ConnectionSnapshot, bool)
}
