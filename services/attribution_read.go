package services

import (
	"context"
	"sort"
	"strings"
	"time"

	"9itchi-statistics-api/models"
	"9itchi-statistics-api/models/api"
	"9itchi-statistics-api/repositories"
)

// AttributionService reads the numbers split by source and the subscriptions in force.
type AttributionService interface {
	// Sources is GET /admin/statistics/sources
	Sources(ctx context.Context, q api.DateRangeQuery) (*api.SourcesResponse, *models.ApiError)
	// Funnel is GET /admin/statistics/funnel
	Funnel(ctx context.Context, q api.DateRangeQuery) (*api.FunnelResponse, *models.ApiError)
	// ActiveSubscriptions is GET /admin/statistics/active-subscriptions
	ActiveSubscriptions(ctx context.Context, q api.DateRangeQuery) (*api.ActiveSubscriptionsResponse, *models.ApiError)
	// Erase is DELETE /internal/users/:id: the numbers stay, the link to the account goes.
	Erase(ctx context.Context, userID string) *models.ApiError
}

type attributionService struct {
	repo repositories.AttributionRepository
}

func NewAttributionService(repo repositories.AttributionRepository) AttributionService {
	return &attributionService{repo: repo}
}

func (s *attributionService) Sources(ctx context.Context, q api.DateRangeQuery) (*api.SourcesResponse, *models.ApiError) {
	from, to, err := parseRange(q)
	if err != nil {
		return nil, badRequest(err.Error())
	}
	rows, err := s.repo.SourceMetrics(ctx, from, to)
	if err != nil {
		return nil, internalError("list source metrics", err)
	}
	values := map[string]map[string]map[string]int64{}
	for _, row := range rows {
		if values[row.Source] == nil {
			values[row.Source] = map[string]map[string]int64{}
		}
		if values[row.Source][row.Name] == nil {
			values[row.Source][row.Name] = map[string]int64{}
		}
		values[row.Source][row.Name][row.Day.Format(time.DateOnly)] = row.Value
	}
	result := &api.SourcesResponse{From: from.Format(time.DateOnly), To: to.Format(time.DateOnly), Sources: []api.SourceMetrics{}}
	registered := map[string]int64{}
	for source, byName := range values {
		item := api.SourceMetrics{Source: source, Metrics: make(map[string]api.MetricSummary, len(sourceMetricNames))}
		for _, name := range sourceMetricNames {
			summary := api.MetricSummary{Series: make([]api.MetricPoint, 0, int(to.Sub(from).Hours()/24)+1)}
			for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
				date := day.Format(time.DateOnly)
				v := byName[name][date]
				summary.Total += v
				summary.Series = append(summary.Series, api.MetricPoint{Day: date, Value: v})
			}
			item.Metrics[name] = summary
		}
		registered[source] = item.Metrics[metricUserRegistered].Total
		result.Sources = append(result.Sources, item)
	}
	sort.Slice(result.Sources, func(i, j int) bool {
		a, b := result.Sources[i].Source, result.Sources[j].Source
		return registered[a] > registered[b] || (registered[a] == registered[b] && a < b)
	})
	return result, nil
}

func (s *attributionService) Funnel(ctx context.Context, q api.DateRangeQuery) (*api.FunnelResponse, *models.ApiError) {
	from, to, err := parseRange(q)
	if err != nil {
		return nil, badRequest(err.Error())
	}
	rows, err := s.repo.Funnel(ctx, from, to)
	if err != nil {
		return nil, internalError("list funnel", err)
	}
	result := &api.FunnelResponse{From: from.Format(time.DateOnly), To: to.Format(time.DateOnly), Sources: make([]api.FunnelSource, 0, len(rows))}
	total := api.FunnelSource{Source: "all"}
	for _, row := range rows {
		total.Registered += row.Registered
		total.FirstCV.Count += row.FirstCV
		total.FirstApplication.Count += row.FirstApplication
		total.Paid.Count += row.Paid
		total.RevenueMillimes += row.RevenueMillimes
		item := api.FunnelSource{Source: row.Source, Registered: row.Registered, RevenueMillimes: row.RevenueMillimes,
			FirstCV: api.FunnelStep{Count: row.FirstCV}, FirstApplication: api.FunnelStep{Count: row.FirstApplication}, Paid: api.FunnelStep{Count: row.Paid}}
		item.SetRates()
		result.Sources = append(result.Sources, item)
	}
	total.SetRates()
	result.Total = total
	return result, nil
}

func (s *attributionService) ActiveSubscriptions(ctx context.Context, q api.DateRangeQuery) (*api.ActiveSubscriptionsResponse, *models.ApiError) {
	from, to, err := parseRange(q)
	if err != nil {
		return nil, badRequest(err.Error())
	}
	days, err := s.repo.ActiveSubscriptions(ctx, from, to)
	if err != nil {
		return nil, internalError("list active subscriptions", err)
	}
	current, err := s.repo.ActiveNow(ctx)
	if err != nil {
		return nil, internalError("count active subscriptions", err)
	}
	result := &api.ActiveSubscriptionsResponse{From: from.Format(time.DateOnly), To: to.Format(time.DateOnly), Current: current,
		Series: make([]api.MetricPoint, 0, len(days))}
	for _, d := range days {
		result.Series = append(result.Series, api.MetricPoint{Day: d.Day.Format(time.DateOnly), Value: d.Value})
	}
	return result, nil
}

func (s *attributionService) Erase(ctx context.Context, userID string) *models.ApiError {
	if !uuidShape.MatchString(userID) {
		return badRequest("invalid user id")
	}
	if err := s.repo.Detach(ctx, strings.ToLower(userID)); err != nil {
		return internalError("detach student", err)
	}
	return nil
}
