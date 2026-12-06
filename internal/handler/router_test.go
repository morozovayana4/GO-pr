package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/order-service/internal/handler"
	"example.com/order-service/internal/order"
	"example.com/order-service/internal/repository/memory"
	"example.com/order-service/internal/service"
	"github.com/stretchr/testify/require"
)

const (
	ordersPath     = "/api/v1/orders"
	firstOrderPath = ordersPath + "/1"
	validOrderBody = `{"items":[{"name":"Pen","quantity":2,"price":150}]}`
	processingBody = `{"status":"processing"}`
)

func TestOrderRoutes(t *testing.T) {
	router := newTestRouter()
	health := request(router, http.MethodGet, "/health", "")
	require.Equal(t, http.StatusOK, health.Code)
	require.Equal(t, "application/json", health.Header().Get("Content-Type"))
	require.JSONEq(t, `{"status":"ok"}`, health.Body.String())

	empty := request(router, http.MethodGet, ordersPath, "")
	require.Equal(t, http.StatusOK, empty.Code)
	require.JSONEq(t, `[]`, empty.Body.String())

	created := request(router, http.MethodPost, ordersPath, validOrderBody)
	require.Equal(t, http.StatusCreated, created.Code)
	require.Equal(t, "application/json", created.Header().Get("Content-Type"))
	var value order.Order
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &value))
	require.Equal(t, int64(1), value.ID)
	require.Equal(t, order.StatusNew, value.Status)
	require.Equal(t, int64(300), value.TotalPrice)
	require.False(t, value.CreatedAt.IsZero())
	require.NotContains(t, created.Body.String(), `"history"`)

	listed := request(router, http.MethodGet, ordersPath, "")
	require.Equal(t, http.StatusOK, listed.Code)
	require.JSONEq(t, "["+created.Body.String()+"]", listed.Body.String())

	loaded := request(router, http.MethodGet, firstOrderPath, "")
	require.Equal(t, http.StatusOK, loaded.Code)
	require.JSONEq(t, created.Body.String(), loaded.Body.String())

	updated := request(router, http.MethodPatch, firstOrderPath+"/status", processingBody)
	require.Equal(t, http.StatusOK, updated.Code)
	var updatedOrder order.Order
	require.NoError(t, json.Unmarshal(updated.Body.Bytes(), &updatedOrder))
	value.Status = order.StatusProcessing
	require.Equal(t, value, updatedOrder)

	history := request(router, http.MethodGet, firstOrderPath+"/history", "")
	require.Equal(t, http.StatusOK, history.Code)
	var changes []order.StatusChange
	require.NoError(t, json.Unmarshal(history.Body.Bytes(), &changes))
	require.Len(t, changes, 2)
	require.Equal(t, order.StatusNew, changes[0].Status)
	require.Equal(t, value.CreatedAt, changes[0].ChangedAt)
	require.Equal(t, order.StatusProcessing, changes[1].Status)
	require.False(t, changes[1].ChangedAt.Before(changes[0].ChangedAt))
}

func TestOrderRouteErrors(t *testing.T) {
	router := newTestRouter()
	require.Equal(t, http.StatusCreated, request(router, http.MethodPost, ordersPath, validOrderBody).Code)

	cases := []struct {
		name, method, path, body string
		status                   int
		code, message            string
	}{
		{"malformed create", http.MethodPost, ordersPath, `{`, http.StatusBadRequest, "INVALID_JSON", "invalid JSON request body"},
		{"trailing JSON", http.MethodPost, ordersPath, validOrderBody + ` {}`, http.StatusBadRequest, "INVALID_JSON", "invalid JSON request body"},
		{"empty order", http.MethodPost, ordersPath, `{"items":[]}`, http.StatusBadRequest, "INVALID_ORDER", "invalid order"},
		{"invalid ID", http.MethodGet, ordersPath + "/0", "", http.StatusBadRequest, "INVALID_ORDER_ID", "order id must be a positive integer"},
		{"missing order", http.MethodGet, ordersPath + "/99", "", http.StatusNotFound, "ORDER_NOT_FOUND", "order not found"},
		{"invalid update ID", http.MethodPatch, ordersPath + "/x/status", processingBody, http.StatusBadRequest, "INVALID_ORDER_ID", "order id must be a positive integer"},
		{"malformed update", http.MethodPatch, firstOrderPath + "/status", `{`, http.StatusBadRequest, "INVALID_JSON", "invalid JSON request body"},
		{"unknown status", http.MethodPatch, firstOrderPath + "/status", `{"status":"other"}`, http.StatusBadRequest, "INVALID_STATUS", "invalid status"},
		{"missing order for update", http.MethodPatch, ordersPath + "/99/status", processingBody, http.StatusNotFound, "ORDER_NOT_FOUND", "order not found"},
		{"invalid transition", http.MethodPatch, firstOrderPath + "/status", `{"status":"completed"}`, http.StatusConflict, "INVALID_STATUS_TRANSITION", "status transition is not allowed"},
		{"invalid history ID", http.MethodGet, ordersPath + "/-1/history", "", http.StatusBadRequest, "INVALID_ORDER_ID", "order id must be a positive integer"},
		{"missing order history", http.MethodGet, ordersPath + "/99/history", "", http.StatusNotFound, "ORDER_NOT_FOUND", "order not found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response := request(router, tc.method, tc.path, tc.body)
			requireAPIError(t, response, tc.status, tc.code, tc.message)
		})
	}
}

func TestConcurrentStatusRequests(t *testing.T) {
	const count = 16
	router := newTestRouter()
	require.Equal(t, http.StatusCreated, request(router, http.MethodPost, ordersPath, validOrderBody).Code)
	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, count)
	for range count {
		go func() {
			<-start
			responses <- request(router, http.MethodPatch, firstOrderPath+"/status", processingBody)
		}()
	}
	close(start)

	succeeded := 0
	for range count {
		response := <-responses
		if response.Code == http.StatusOK {
			succeeded++
			continue
		}
		requireAPIError(t, response, http.StatusConflict, "INVALID_STATUS_TRANSITION", "status transition is not allowed")
	}
	require.Equal(t, 1, succeeded)

	history := request(router, http.MethodGet, firstOrderPath+"/history", "")
	require.Equal(t, http.StatusOK, history.Code)
	var changes []order.StatusChange
	require.NoError(t, json.Unmarshal(history.Body.Bytes(), &changes))
	require.Len(t, changes, 2)
	require.Equal(t, order.StatusProcessing, changes[1].Status)
}

func TestOrderRouteInternalError(t *testing.T) {
	cases := []struct {
		name string
		list func() ([]order.Order, error)
	}{
		{"service error", func() ([]order.Order, error) { return nil, errors.New("private error details") }},
		{"service panic", func() ([]order.Order, error) { panic("private panic details") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			router := handler.NewRouter(listService{list: tc.list}, slog.New(slog.NewJSONHandler(io.Discard, nil)))
			response := request(router, http.MethodGet, ordersPath, "")
			requireAPIError(t, response, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
			require.Equal(t, http.StatusOK, request(router, http.MethodGet, "/health", "").Code)
		})
	}
}

type listService struct {
	handler.OrderService
	list func() ([]order.Order, error)
}

func (s listService) List(context.Context) ([]order.Order, error) {
	return s.list()
}

func newTestRouter() http.Handler {
	return handler.NewRouter(service.NewOrderService(memory.NewOrderRepository()), slog.New(slog.NewJSONHandler(io.Discard, nil)))
}

func request(router http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	return response
}

func requireAPIError(t *testing.T, response *httptest.ResponseRecorder, status int, code, message string) {
	t.Helper()
	require.Equal(t, status, response.Code)
	require.Equal(t, "application/json", response.Header().Get("Content-Type"))
	var got map[string]string
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &got))
	require.Equal(t, map[string]string{"code": code, "error": message}, got)
}
