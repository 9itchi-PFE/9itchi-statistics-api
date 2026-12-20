package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9itchi-statistics-api/models"
	"9itchi-statistics-api/models/api"
	"9itchi-statistics-api/services"
	"9itchi-statistics-api/services/mocks"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestInternalEventRouteRequiresAPIKey(t *testing.T) {
	t.Setenv("INTERNAL_API_KEY", "internal-secret")
	t.Setenv("INTERNAL_API_KEY_REQUIRED", "true")
	gin.SetMode(gin.TestMode)
	svc := &mocks.StatisticsService{
		RecordEventFunc: func(_ context.Context, req api.EventRequest) (*api.EventResponse, *models.ApiError) {
			return &api.EventResponse{Name: req.Type, Day: "2026-01-01", Value: 1}, nil
		},
	}
	r := InitializeRouter(&services.Services{Statistics: svc})

	request := httptest.NewRequest(http.MethodPost, "/internal/events", strings.NewReader(`{"type":"email.sent"}`))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	r.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusUnauthorized, recorder.Code)

	request = httptest.NewRequest(http.MethodPost, "/internal/events", strings.NewReader(`{"type":"email.sent"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-api-key", "internal-secret")
	recorder = httptest.NewRecorder()
	r.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusAccepted, recorder.Code)
}

func TestAttributionRoutesAreProtected(t *testing.T) {
	t.Setenv("INTERNAL_API_KEY", "internal-secret")
	t.Setenv("INTERNAL_API_KEY_REQUIRED", "true")
	gin.SetMode(gin.TestMode)
	r := InitializeRouter(&services.Services{Attribution: erasing{}})

	for _, path := range []string{"/admin/statistics/sources", "/admin/statistics/funnel", "/admin/statistics/active-subscriptions"} {
		recorder := httptest.NewRecorder()
		r.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusUnauthorized, recorder.Code, path)
	}

	erase := func(key string) int {
		request := httptest.NewRequest(http.MethodDelete, "/internal/users/11111111-1111-4111-8111-111111111111", nil)
		request.Header.Set("x-api-key", key)
		recorder := httptest.NewRecorder()
		r.ServeHTTP(recorder, request)
		return recorder.Code
	}
	require.Equal(t, http.StatusUnauthorized, erase("wrong"))
	require.Equal(t, http.StatusNoContent, erase("internal-secret"))
}

// erasing is an AttributionService that only erases.
type erasing struct{ services.AttributionService }

func (erasing) Erase(context.Context, string) *models.ApiError { return nil }

func TestPaymentsRouteIsAdminOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &mocks.StatisticsService{
		PaymentsFunc: func(context.Context, api.DateRangeQuery) (*api.PaymentsResponse, *models.ApiError) {
			return &api.PaymentsResponse{}, nil
		},
	}
	r := InitializeRouter(&services.Services{Statistics: svc})
	request := httptest.NewRequest(http.MethodGet, "/admin/statistics/payments", nil)
	recorder := httptest.NewRecorder()
	r.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusUnauthorized, recorder.Code)
}
