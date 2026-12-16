package admin

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/centrifugal/centrifugo/v6/internal/confighelpers"
	"github.com/centrifugal/centrifugo/v6/internal/monitorprovider"
	"github.com/google/uuid"
)

// --- error response helpers -------------------------------------------------

func writeJSONError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    code,
		"message": msg,
	})
}

// randomHex returns n random hex-encoded bytes.
func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// --- registerRawDeviceRoutes wires the three raw device monitor endpoints onto
// the admin ServeMux. It MUST be called before the catch-all static resource
// handler so that these patterns are preferred.
func registerRawDeviceRoutes(h *Handler, mux *http.ServeMux, prefix string) {
	// Prefix has already been trimmed of trailing slashes by NewHandler.
	root := prefix + "/admin/rawdevice"
	mux.Handle(root+"/summary", h.adminSecureTokenAuth(http.HandlerFunc(h.rawDeviceSummaryHandler)))
	mux.Handle(root+"/connections", h.adminSecureTokenAuth(http.HandlerFunc(h.rawDeviceConnectionsHandler)))
	mux.Handle(root+"/connections/", h.adminSecureTokenAuth(http.HandlerFunc(h.rawDeviceConnectionDetailHandler)))

	// Monitor session endpoint — creates a dedicated Monitor user and returns a
	// Connection JWT for the centrifuge-js client plus WebSocket URL and expiry.
	mux.Handle(root+"/monitor/session", h.adminSecureTokenAuth(http.HandlerFunc(h.monitorSessionHandler)))
}

// --- Raw Device Monitor API -------------------------------------------------

// rawDeviceSummaryHandler responds with the dashboard counters.
// GET /admin/rawdevice/summary
func (h *Handler) rawDeviceSummaryHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	provider := h.monitorProvider()
	if provider == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "rawdevice not enabled")
		return
	}

	s := provider.MonitorSummary()
	_ = json.NewEncoder(w).Encode(s)
}

// rawDeviceConnectionsHandler responds with a paginated, filterable list of
// currently registered raw device connections.
// GET /admin/rawdevice/connections?page=1&page_size=20&device_id=&client_id=&state=
func (h *Handler) rawDeviceConnectionsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	provider := h.monitorProvider()
	if provider == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "rawdevice not enabled")
		return
	}

	q := r.URL.Query()

	// Parse pagination with sensible defaults and a hard cap.
	page := 1
	if v := q.Get("page"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			page = n
		}
	}
	pageSize := 20
	if v := q.Get("page_size"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			pageSize = n
		}
	}
	const maxPageSize = 100
	if pageSize > maxPageSize {
		pageSize = maxPageSize
	}

	filterDeviceID := strings.TrimSpace(q.Get("device_id"))
	filterClientID := strings.TrimSpace(q.Get("client_id"))
	filterState := strings.TrimSpace(q.Get("state"))

	all := provider.ListConnections()

	// Filter in memory (cheap because the manager already gave us a snapshot
	// without holding its lock). For a future very large scale we would
	// move filtering to the manager and index by device_id/state.
	filtered := all[:0:0]
	for _, snap := range all {
		if filterDeviceID != "" && snap.DeviceID != filterDeviceID {
			continue
		}
		if filterClientID != "" && snap.ClientID != filterClientID {
			continue
		}
		if filterState != "" && snap.State != filterState {
			continue
		}
		filtered = append(filtered, snap)
	}

	total := len(filtered)
	start := (page - 1) * pageSize
	end := start + pageSize
	if start > total {
		start = total
	}
	if end > total {
		end = total
	}

	resp := struct {
		Total    int                                  `json:"total"`
		Page     int                                  `json:"page"`
		PageSize int                                  `json:"page_size"`
		Items    []monitorprovider.ConnectionSnapshot `json:"items"`
	}{
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Items:    filtered[start:end],
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// rawDeviceConnectionDetailHandler responds with the snapshot of a single
// connection identified in the URL path.
// GET /admin/rawdevice/connections/{client_id}
func (h *Handler) rawDeviceConnectionDetailHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	provider := h.monitorProvider()
	if provider == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "rawdevice not enabled")
		return
	}

	// /admin/rawdevice/connections/{client_id} — strip prefix and trailing slash.
	prefix := "/admin/rawdevice/connections/"
	id := strings.TrimPrefix(r.URL.Path, prefix)
	id = strings.TrimSuffix(id, "/")
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "missing client_id")
		return
	}

	snap, ok := provider.GetConnection(id)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "connection not found")
		return
	}
	_ = json.NewEncoder(w).Encode(snap)
}

// --- Monitor Session ---------------------------------------------------------

const monitorTokenTTLSeconds = 24 * 3600 // 24h

// monitorSessionHandler creates a dedicated Monitor user for the admin who
// wants to listen in on a RawDevice's real-time traffic. The caller is
// expected to supply the device_id to watch. Returns a fresh centrifuge-js
// Connection JWT plus the canonical WebSocket endpoint so the front-end can
// open an independent Server-side Subscription channel.
//
// POST /admin/rawdevice/monitor/session
// Body (optional): {"device_id": "394"}
func (h *Handler) monitorSessionHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	provider := h.monitorProvider()
	if provider == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "rawdevice not enabled")
		return
	}
	if h.cfgContainer == nil {
		writeJSONError(w, http.StatusInternalServerError, "server not configured")
		return
	}

	// Parse optional body – device_id helps audit/logging, it's not strictly
	// required to generate the token since the Server-side Subscription model
	// lets us subscribe the Monitor user to any channel via Admin API after
	// the connection is up.
	var body struct {
		DeviceID string `json:"device_id"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
	deviceID := strings.TrimSpace(body.DeviceID)

	// Generate a unique Monitor user id for this session. Prefix keeps admin
	// connections easily identifiable in node introspection tools.
	monitorUserID := "monitor-" + uuid.NewString()

	cfg := h.cfgContainer.Config()

	// Build a small info payload we embed in the JWT for troubleshooting.
	info := json.RawMessage(`{"monitor":true}`)
	if deviceID != "" {
		info = json.RawMessage(`{"monitor":true,"device_id":"` + deviceID + `"}`)
	}

	// Issue a Connection JWT using the same signing key as all other Centrifugo
	// client tokens. No channels are pre-authorized – the Server-side
	// Subscription is controlled entirely via Admin API subscribe calls after
	// the centrifuge-js connection is established, so we keep the token minimal.
	connectionToken, err := confighelpers.GenerateConnectionToken(
		cfg.Client.Token,
		monitorUserID,
		monitorTokenTTLSeconds,
		nil,
		info,
	)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to generate connection token: "+err.Error())
		return
	}

	expiresAt := time.Now().Add(time.Duration(monitorTokenTTLSeconds) * time.Second).Unix()

	// Derive the canonical WebSocket URL from the incoming request so the
	// front-end does not need to hard-code it in the source.
	wsURL := h.deriveWSURL(r)

	resp := struct {
		UserID          string `json:"user_id"`
		ConnectionToken string `json:"connection_token"`
		ExpiresAt       int64  `json:"expires_at"`
		DeviceID        string `json:"device_id,omitempty"`
		WSURL           string `json:"ws_url"`
	}{
		UserID:          monitorUserID,
		ConnectionToken: connectionToken,
		ExpiresAt:       expiresAt,
		DeviceID:        deviceID,
		WSURL:           wsURL,
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// deriveWSURL builds the canonical WebSocket endpoint URL from an incoming
// HTTP request. It respects reverse proxies (X-Forwarded-*) and the Centrifugo
// WebSocket handler path "/connection/websocket".
func (h *Handler) deriveWSURL(r *http.Request) string {
	scheme := "ws"
	if r.TLS != nil {
		scheme = "wss"
	}
	// Respect common reverse-proxy header for scheme override.
	if fwd := r.Header.Get("X-Forwarded-Proto"); fwd != "" {
		if strings.EqualFold(fwd, "https") {
			scheme = "wss"
		}
	}

	host := r.Host
	if fwd := r.Header.Get("X-Forwarded-Host"); fwd != "" {
		host = fwd
	}

	return scheme + "://" + host + "/connection/websocket"
}
