package admin

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/centrifugal/centrifugo/v6/internal/monitorprovider"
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

// --- registerRawDeviceRoutes wires the three raw device monitor endpoints onto
// the admin ServeMux. It MUST be called before the catch-all static resource
// handler so that these patterns are preferred.
func registerRawDeviceRoutes(h *Handler, mux *http.ServeMux, prefix string) {
	// Prefix has already been trimmed of trailing slashes by NewHandler.
	root := prefix + "/admin/rawdevice"
	mux.Handle(root+"/summary", h.adminSecureTokenAuth(http.HandlerFunc(h.rawDeviceSummaryHandler)))
	mux.Handle(root+"/connections", h.adminSecureTokenAuth(http.HandlerFunc(h.rawDeviceConnectionsHandler)))
	mux.Handle(root+"/connections/", h.adminSecureTokenAuth(http.HandlerFunc(h.rawDeviceConnectionDetailHandler)))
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
		Total    int                                    `json:"total"`
		Page     int                                    `json:"page"`
		PageSize int                                    `json:"page_size"`
		Items    []monitorprovider.ConnectionSnapshot   `json:"items"`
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
