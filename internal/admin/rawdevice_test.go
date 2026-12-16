package admin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/centrifugo/v6/internal/configtypes"
	"github.com/centrifugal/centrifugo/v6/internal/monitorprovider"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
)

// fakeMonitorProvider is a minimal fake monitorprovider for unit tests.
type fakeMonitorProvider struct {
	summary  monitorprovider.MonitorSummary
	list     []monitorprovider.ConnectionSnapshot
	byID     map[string]monitorprovider.ConnectionSnapshot
	enable   bool
}

func newFakeProvider() *fakeMonitorProvider {
	return &fakeMonitorProvider{byID: map[string]monitorprovider.ConnectionSnapshot{}}
}

func (f *fakeMonitorProvider) MonitorSummary() monitorprovider.MonitorSummary { return f.summary }
func (f *fakeMonitorProvider) ListConnections() []monitorprovider.ConnectionSnapshot {
	return f.list
}
func (f *fakeMonitorProvider) GetConnection(id string) (monitorprovider.ConnectionSnapshot, bool) {
	s, ok := f.byID[id]
	return s, ok
}

// newTestHandler creates a Handler with a fake provider wired in.
func newTestHandler(t *testing.T, provider monitorprovider.MonitorProvider, insecure bool) *Handler {
	t.Helper()
	cfg := configtypes.Admin{
		Enabled:  true,
		Insecure: insecure,
	}
	if !insecure {
		cfg.Password = "adminpass"
		cfg.Secret = "secret"
	}
	node := &centrifuge.Node{}
	h, err := NewHandler(node, nil, nil, cfg)
	require.NoError(t, err)
	if provider != nil {
		h.SetMonitorProvider(provider)
	}
	return h
}

// authCookie runs /admin/auth to get a valid session cookie, returns its value.
func authCookie(t *testing.T, h *Handler, insecure bool) *http.Cookie {
	t.Helper()
	if insecure {
		return nil
	}
	form := strings.NewReader("password=adminpass")
	req := httptest.NewRequest(http.MethodPost, "/admin/auth", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	return rec.Result().Cookies()[0]
}

func TestRawDeviceAPISummary_UnenabledReturns503(t *testing.T) {
	h := newTestHandler(t, nil, true)

	req := httptest.NewRequest(http.MethodGet, "/admin/rawdevice/summary", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestRawDeviceAPISummary_Unauthorized(t *testing.T) {
	h := newTestHandler(t, newFakeProvider(), false)

	// No auth token → 401.
	req := httptest.NewRequest(http.MethodGet, "/admin/rawdevice/summary", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestRawDeviceAPISummary_OK(t *testing.T) {
	provider := newFakeProvider()
	provider.summary = monitorprovider.MonitorSummary{
		TotalConnections:     13,
		AuthenticatedDevices: 12,
		Authenticating:       1,
		AuthFailureTotal:     3,
	}
	h := newTestHandler(t, provider, true)

	req := httptest.NewRequest(http.MethodGet, "/admin/rawdevice/summary", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var got monitorprovider.MonitorSummary
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.EqualValues(t, 13, got.TotalConnections)
	require.EqualValues(t, 12, got.AuthenticatedDevices)
	require.EqualValues(t, 1, got.Authenticating)
	require.EqualValues(t, 3, got.AuthFailureTotal)
}

func TestRawDeviceAPIConnections_DefaultPagination(t *testing.T) {
	provider := newFakeProvider()
	provider.list = []monitorprovider.ConnectionSnapshot{
		snap("a", "device-1", "authenticated"),
		snap("b", "device-2", "authenticating"),
		snap("c", "", "connected"),
	}
	h := newTestHandler(t, provider, true)

	req := httptest.NewRequest(http.MethodGet, "/admin/rawdevice/connections", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Total    int                               `json:"total"`
		Page     int                               `json:"page"`
		PageSize int                               `json:"page_size"`
		Items    []monitorprovider.ConnectionSnapshot `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 3, resp.Total)
	require.Equal(t, 1, resp.Page)
	require.Equal(t, 20, resp.PageSize)
	require.Len(t, resp.Items, 3)
}

func TestRawDeviceAPIConnections_ClientIDFilter(t *testing.T) {
	provider := newFakeProvider()
	provider.list = []monitorprovider.ConnectionSnapshot{
		snap("ca", "d1", "authenticated"),
		snap("cb", "d2", "authenticated"),
		snap("cc", "d3", "connected"),
	}
	h := newTestHandler(t, provider, true)

	req := httptest.NewRequest(http.MethodGet, "/admin/rawdevice/connections?client_id=cb", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Total int
		Items []monitorprovider.ConnectionSnapshot
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 1, resp.Total)
	require.Equal(t, "cb", resp.Items[0].ClientID)
}

func TestRawDeviceAPIConnections_DeviceIDFilter(t *testing.T) {
	provider := newFakeProvider()
	provider.list = []monitorprovider.ConnectionSnapshot{
		snap("ca", "d1", "authenticated"),
		snap("cb", "d2", "authenticated"),
	}
	h := newTestHandler(t, provider, true)

	req := httptest.NewRequest(http.MethodGet, "/admin/rawdevice/connections?device_id=d2", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	var resp struct {
		Total int
		Items []monitorprovider.ConnectionSnapshot
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 1, resp.Total)
	require.Equal(t, "cb", resp.Items[0].ClientID)
}

func TestRawDeviceAPIConnections_StateFilter(t *testing.T) {
	provider := newFakeProvider()
	provider.list = []monitorprovider.ConnectionSnapshot{
		snap("ca", "d1", "authenticated"),
		snap("cb", "", "connected"),
		snap("cc", "", "authenticating"),
	}
	h := newTestHandler(t, provider, true)

	req := httptest.NewRequest(http.MethodGet, "/admin/rawdevice/connections?state=connected", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	var resp struct {
		Total int
		Items []monitorprovider.ConnectionSnapshot
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 1, resp.Total)
	require.Equal(t, "cb", resp.Items[0].ClientID)
}

func TestRawDeviceAPIConnections_Pagination(t *testing.T) {
	provider := newFakeProvider()
	for i := 0; i < 5; i++ {
		provider.list = append(provider.list, snap(fmt.Sprintf("c%d", i), fmt.Sprintf("d%d", i), "authenticated"))
	}
	h := newTestHandler(t, provider, true)

	req := httptest.NewRequest(http.MethodGet, "/admin/rawdevice/connections?page=2&page_size=2", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	var resp struct {
		Total    int                                  `json:"total"`
		Page     int                                  `json:"page"`
		PageSize int                                  `json:"page_size"`
		Items    []monitorprovider.ConnectionSnapshot `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 5, resp.Total)
	require.Equal(t, 2, resp.Page)
	require.Equal(t, 2, resp.PageSize)
	require.Len(t, resp.Items, 2)
}

func TestRawDeviceAPIConnections_PageSizeCapped(t *testing.T) {
	provider := newFakeProvider()
	provider.list = make([]monitorprovider.ConnectionSnapshot, 150)
	for i := range provider.list {
		provider.list[i] = snap(fmt.Sprintf("c%d", i), "d", "authenticated")
	}
	h := newTestHandler(t, provider, true)

	req := httptest.NewRequest(http.MethodGet, "/admin/rawdevice/connections?page_size=9999", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	var resp struct {
		PageSize int                                  `json:"page_size"`
		Items    []monitorprovider.ConnectionSnapshot `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 100, resp.PageSize)
	require.Len(t, resp.Items, 100)
}

func TestRawDeviceAPIConnectionDetail_Found(t *testing.T) {
	provider := newFakeProvider()
	provider.byID["cid-42"] = snap("cid-42", "device-100", "authenticated")
	h := newTestHandler(t, provider, true)

	req := httptest.NewRequest(http.MethodGet, "/admin/rawdevice/connections/cid-42", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var got monitorprovider.ConnectionSnapshot
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "cid-42", got.ClientID)
	require.Equal(t, "device-100", got.DeviceID)
}

func TestRawDeviceAPIConnectionDetail_NotFound(t *testing.T) {
	provider := newFakeProvider()
	provider.byID["existing"] = snap("existing", "d", "authenticated")
	h := newTestHandler(t, provider, true)

	req := httptest.NewRequest(http.MethodGet, "/admin/rawdevice/connections/missing", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestRawDeviceAPIConnectionDetail_EmptyID(t *testing.T) {
	provider := newFakeProvider()
	h := newTestHandler(t, provider, true)

	req := httptest.NewRequest(http.MethodGet, "/admin/rawdevice/connections/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestRawDeviceAPI_RequiresAuth(t *testing.T) {
	provider := newFakeProvider()
	h := newTestHandler(t, provider, false) // insecure=false, auth required

	// All three endpoints should be 401 without token.
	for _, path := range []string{
		"/admin/rawdevice/summary",
		"/admin/rawdevice/connections",
		"/admin/rawdevice/connections/cid",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusUnauthorized, rec.Code, "path=%s", path)
	}
}

func TestRawDeviceAPI_WithAuthCookie(t *testing.T) {
	provider := newFakeProvider()
	provider.summary = monitorprovider.MonitorSummary{TotalConnections: 2}
	h := newTestHandler(t, provider, false)

	// POST /admin/auth to get the secure token.
	form := strings.NewReader("password=adminpass")
	loginReq := httptest.NewRequest(http.MethodPost, "/admin/auth", form)
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	require.Equal(t, http.StatusOK, loginRec.Code, loginRec.Body.String())
	var loginResp struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(loginRec.Body.Bytes(), &loginResp))
	require.NotEmpty(t, loginResp.Token)

	// Use token via Authorization: token <value> header.
	req := httptest.NewRequest(http.MethodGet, "/admin/rawdevice/summary", nil)
	req.Header.Set("Authorization", "token "+loginResp.Token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func snap(id, device, state string) monitorprovider.ConnectionSnapshot {
	return monitorprovider.ConnectionSnapshot{
		ClientID:    id,
		DeviceID:    device,
		State:       state,
		RemoteIP:    "127.0.0.1:5000",
		ConnectedAt: time.Unix(1700000000, 0),
		Duration:    100,
	}
}
