package services

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"time"

	"9itchi-statistics-api/core"
	"9itchi-statistics-api/models"
	"9itchi-statistics-api/models/api"
	"9itchi-statistics-api/models/db"
	"9itchi-statistics-api/models/mapping"
	"9itchi-statistics-api/repositories"
	"9itchi-statistics-api/utils"

	"go.uber.org/zap"
)

const maxRangeDays = 366

const (
	metricUserRegistered      = "user_registered"
	metricEmailSent           = "email_sent"
	metricEmailFailed         = "email_failed"
	metricEmailOpened         = "email_opened"
	metricJobsMatched         = "jobs_matched"
	metricSubscriptionCreated = "subscription_created"
	metricPaymentCompleted    = "payment_completed"
	metricPaymentFailed       = "payment_failed"
	// metricPaymentAbandoned counts payments the student left: not failures, not in the success rate.
	metricPaymentAbandoned = "payment_abandoned"
	// Students who did it for the first time that day: their first CV, what they look for, their first application.
	metricFirstCV          = "first_cv"
	metricFirstPreferences = "first_preferences"
	metricFirstApplication = "first_application"
	// metricReplies counts the applications marked as answered by the company that day.
	metricReplies = "replies"
	// metricRevenueMillimes sums what the completed payments brought, in millimes (1/1000 TND).
	metricRevenueMillimes = "revenue_millimes"
)

type eventRecorder func(context.Context, time.Time) (*db.Metric, error)

// StatisticsService holds all business logic for statistics. Handlers stay thin.
type StatisticsService interface {
	RecordEvent(ctx context.Context, req api.EventRequest) (*api.EventResponse, *models.ApiError)
	ConsumeEvent(ctx context.Context, event string, payload map[string]any) error
	Overview(ctx context.Context, q api.DateRangeQuery) (*api.DashboardResponse, *models.ApiError)
	Registrations(ctx context.Context, q api.DateRangeQuery) (*api.DashboardResponse, *models.ApiError)
	Emails(ctx context.Context, q api.DateRangeQuery) (*api.DashboardResponse, *models.ApiError)
	Subscriptions(ctx context.Context, q api.DateRangeQuery) (*api.DashboardResponse, *models.ApiError)
	Revenue(ctx context.Context, q api.DateRangeQuery) (*api.DashboardResponse, *models.ApiError)
	Payments(ctx context.Context, q api.DateRangeQuery) (*api.PaymentsResponse, *models.ApiError)
}

type statisticsService struct {
	repo   repositories.StatisticsRepository
	tx     repositories.Transactor
	attr   repositories.AttributionRepository
	events map[string]eventRecorder
}

// Option configures the statistics service.
type Option func(*statisticsService)

// WithAttribution makes the consumer also follow each student by source (see attribution.go); without it events
// are only counted globally.
func WithAttribution(attr repositories.AttributionRepository) Option {
	return func(s *statisticsService) { s.attr = attr }
}

// WithTransactor counts an event in one transaction: its id, its metric and, for a payment, its amount go
// together or not at all, so a delivery that fails half way is counted whole when it comes again.
func WithTransactor(tx repositories.Transactor) Option {
	return func(s *statisticsService) { s.tx = tx }
}

func NewStatisticsService(repo repositories.StatisticsRepository, opts ...Option) StatisticsService {
	s := &statisticsService{repo: repo}
	for _, o := range opts {
		o(s)
	}
	s.events = map[string]eventRecorder{
		core.EventUserRegistered:        s.incrementer(metricUserRegistered),
		core.EventEmailSent:             s.incrementer(metricEmailSent),
		core.EventEmailFailed:           s.incrementer(metricEmailFailed),
		core.EventEmailOpened:           s.incrementer(metricEmailOpened),
		core.EventJobsMatched:           s.incrementer(metricJobsMatched),
		core.EventSubscriptionCreated:   s.incrementer(metricSubscriptionCreated),
		core.EventPaymentCompleted:      s.incrementer(metricPaymentCompleted),
		core.EventPaymentFailed:         s.failureRecorder(unknownLabel, unknownLabel, ""),
		core.EventCVFirstImported:       s.incrementer(metricFirstCV),
		core.EventPreferencesFirstSaved: s.incrementer(metricFirstPreferences),
		core.EventApplicationFirstSent:  s.incrementer(metricFirstApplication),
		core.EventApplicationReplied:    s.incrementer(metricReplies),
	}
	return s
}

func (s *statisticsService) incrementer(name string) eventRecorder {
	return func(ctx context.Context, at time.Time) (*db.Metric, error) {
		return s.repo.Increment(ctx, name, at)
	}
}

// failureRecorder counts a failed payment: the day's metric and its stage/reason/code row, together.
func (s *statisticsService) failureRecorder(stage, reason, code string) eventRecorder {
	return func(ctx context.Context, at time.Time) (*db.Metric, error) {
		metric, err := s.repo.Increment(ctx, metricPaymentFailed, at)
		if err != nil {
			return nil, err
		}
		if err := s.repo.AddFailure(ctx, at, stage, reason, code); err != nil {
			return nil, err
		}
		return metric, nil
	}
}

const unknownLabel = "unknown"

var declineCode = regexp.MustCompile(`^-?[0-9]{1,6}$`)

// codeLabel keeps a bank decline code only when it is a short number; anything else is "".
func codeLabel(v any) string {
	if s, _ := v.(string); declineCode.MatchString(s) {
		return s
	}
	return ""
}

var (
	failureStages  = map[string]bool{"checkout_error": true, "return_failed": true, "webhook": true, "pending_timeout": true}
	failureReasons = map[string]bool{"provider_unavailable": true, "provider_error": true, "declined": true, "abandoned": true}
)

// failureLabel keeps a stage or reason from an event only when it is a known one: nothing else is stored.
func failureLabel(v any, known map[string]bool) string {
	if s, _ := v.(string); known[s] {
		return s
	}
	return unknownLabel
}

func (s *statisticsService) RecordEvent(ctx context.Context, req api.EventRequest) (*api.EventResponse, *models.ApiError) {
	dispatch, ok := s.events[req.Type]
	if !ok {
		return nil, badRequest("unsupported event type")
	}
	at := time.Now().UTC()
	if req.TS != nil {
		at = req.TS.UTC()
	}
	metric, err := dispatch(ctx, at)
	if err != nil {
		return nil, internalError("increment metric", err)
	}
	return mapping.MetricToEventResponse(metric), nil
}

// ConsumeEvent counts one event from the broker, once: an event whose id was already counted adds nothing.
func (s *statisticsService) ConsumeEvent(ctx context.Context, event string, payload map[string]any) error {
	if s.tx == nil {
		return s.consume(ctx, event, payload)
	}
	return s.tx.WithTx(ctx, func(ctx context.Context) error { return s.consume(ctx, event, payload) })
}

func (s *statisticsService) consume(ctx context.Context, event string, payload map[string]any) error {
	if id, _ := payload[core.EventIDKey].(string); id != "" {
		fresh, err := s.repo.Claim(ctx, id)
		if err != nil {
			return err
		}
		if !fresh {
			utils.Logger.Info("event already counted", zap.String("event", event))
			return nil
		}
	}
	req := api.EventRequest{Type: event}
	if raw, exists := payload["ts"]; exists && raw != nil {
		switch value := raw.(type) {
		case string:
			at, err := time.Parse(time.RFC3339, value)
			if err != nil {
				return errors.New("invalid event timestamp")
			}
			req.TS = &at
		case time.Time:
			req.TS = &value
		default:
			return errors.New("invalid event timestamp")
		}
	}
	// A failed payment carries its stage and reason; the generic route only knows it failed.
	if event == core.EventPaymentFailed {
		at := time.Now().UTC()
		if req.TS != nil {
			at = req.TS.UTC()
		}
		record := s.failureRecorder(failureLabel(payload["stage"], failureStages), failureLabel(payload["reason"], failureReasons), codeLabel(payload["code"]))
		// A payment the student left is counted apart: not a failure.
		if payload["reason"] == "abandoned" {
			record = s.incrementer(metricPaymentAbandoned)
		}
		_, err := record(ctx, at)
		return err
	}
	_, apiErr := s.RecordEvent(ctx, req)
	if apiErr != nil {
		return apiErr.Error
	}
	at := time.Now().UTC()
	if req.TS != nil {
		at = req.TS.UTC()
	}
	// A completed payment also counts for what it brought. A payment of 0 (a code that covers the price) adds nothing.
	if event == core.EventPaymentCompleted {
		if amount := millimesOf(payload["amount_millimes"]); amount > 0 {
			if _, err := s.repo.Add(ctx, metricRevenueMillimes, at, amount); err != nil {
				return err
			}
		}
	}
	return s.attribute(ctx, event, payload, at)
}

// millimesOf reads an amount from an event: a JSON number, or an integer when the event did not travel.
func millimesOf(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	}
	return 0
}

func (s *statisticsService) Overview(ctx context.Context, q api.DateRangeQuery) (*api.DashboardResponse, *models.ApiError) {
	return s.dashboard(ctx, q, allMetricNames())
}

func (s *statisticsService) Registrations(ctx context.Context, q api.DateRangeQuery) (*api.DashboardResponse, *models.ApiError) {
	return s.dashboard(ctx, q, []string{metricUserRegistered})
}

func (s *statisticsService) Emails(ctx context.Context, q api.DateRangeQuery) (*api.DashboardResponse, *models.ApiError) {
	return s.dashboard(ctx, q, []string{metricEmailFailed, metricEmailOpened, metricEmailSent})
}

func (s *statisticsService) Subscriptions(ctx context.Context, q api.DateRangeQuery) (*api.DashboardResponse, *models.ApiError) {
	return s.dashboard(ctx, q, []string{metricSubscriptionCreated})
}

func (s *statisticsService) Revenue(ctx context.Context, q api.DateRangeQuery) (*api.DashboardResponse, *models.ApiError) {
	return s.dashboard(ctx, q, []string{metricPaymentCompleted, metricRevenueMillimes})
}

func (s *statisticsService) Payments(ctx context.Context, q api.DateRangeQuery) (*api.PaymentsResponse, *models.ApiError) {
	from, to, err := parseRange(q)
	if err != nil {
		return nil, badRequest(err.Error())
	}
	rows, err := s.repo.List(ctx, from, to)
	if err != nil {
		return nil, internalError("list metrics", err)
	}
	failures, err := s.repo.Failures(ctx, from, to)
	if err != nil {
		return nil, internalError("list payment failures", err)
	}
	completed, failed, abandoned := map[string]int64{}, map[string]int64{}, map[string]int64{}
	for _, row := range rows {
		switch row.Name {
		case metricPaymentCompleted:
			completed[row.Day.Format(time.DateOnly)] = row.Value
		case metricPaymentFailed:
			failed[row.Day.Format(time.DateOnly)] = row.Value
		case metricPaymentAbandoned:
			abandoned[row.Day.Format(time.DateOnly)] = row.Value
		}
	}
	result := &api.PaymentsResponse{
		From:     from.Format(time.DateOnly),
		To:       to.Format(time.DateOnly),
		Days:     make([]api.PaymentDay, 0, int(to.Sub(from).Hours()/24)+1),
		ByStage:  []api.PaymentStageCount{},
		ByReason: []api.PaymentReasonCount{},
		ByCode:   []api.PaymentCodeCount{},
	}
	for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
		date := day.Format(time.DateOnly)
		result.Completed += completed[date]
		result.Failed += failed[date]
		result.Abandoned += abandoned[date]
		result.Days = append(result.Days, api.PaymentDay{Day: date, Completed: completed[date], Failed: failed[date], Abandoned: abandoned[date]})
	}
	if total := result.Completed + result.Failed; total > 0 {
		rate := float64(result.Completed) / float64(total)
		result.SuccessRate = &rate
	}
	stages, reasons, codes := map[string]int64{}, map[string]int64{}, map[string]int64{}
	for _, f := range failures {
		stages[f.Stage] += f.Count
		reasons[f.Reason] += f.Count
		if f.Code != "" {
			codes[f.Code] += f.Count
		}
	}
	for stage, n := range stages {
		result.ByStage = append(result.ByStage, api.PaymentStageCount{Stage: stage, Count: n})
	}
	for reason, n := range reasons {
		result.ByReason = append(result.ByReason, api.PaymentReasonCount{Reason: reason, Count: n})
	}
	for code, n := range codes {
		result.ByCode = append(result.ByCode, api.PaymentCodeCount{Code: code, Count: n})
	}
	sort.Slice(result.ByStage, func(i, j int) bool {
		a, b := result.ByStage[i], result.ByStage[j]
		return a.Count > b.Count || (a.Count == b.Count && a.Stage < b.Stage)
	})
	sort.Slice(result.ByReason, func(i, j int) bool {
		a, b := result.ByReason[i], result.ByReason[j]
		return a.Count > b.Count || (a.Count == b.Count && a.Reason < b.Reason)
	})
	sort.Slice(result.ByCode, func(i, j int) bool {
		a, b := result.ByCode[i], result.ByCode[j]
		return a.Count > b.Count || (a.Count == b.Count && a.Code < b.Code)
	})
	return result, nil
}

func (s *statisticsService) dashboard(ctx context.Context, q api.DateRangeQuery, names []string) (*api.DashboardResponse, *models.ApiError) {
	from, to, err := parseRange(q)
	if err != nil {
		return nil, badRequest(err.Error())
	}
	rows, err := s.repo.List(ctx, from, to)
	if err != nil {
		return nil, internalError("list metrics", err)
	}
	values := make(map[string]map[string]int64, len(names))
	for _, name := range names {
		values[name] = make(map[string]int64)
	}
	for _, row := range rows {
		if values[row.Name] != nil {
			values[row.Name][row.Day.Format(time.DateOnly)] = row.Value
		}
	}
	result := &api.DashboardResponse{
		From:    from.Format(time.DateOnly),
		To:      to.Format(time.DateOnly),
		Metrics: make(map[string]api.MetricSummary, len(names)),
	}
	for _, name := range names {
		summary := api.MetricSummary{Series: make([]api.MetricPoint, 0, int(to.Sub(from).Hours()/24)+1)}
		for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
			date := day.Format(time.DateOnly)
			value := values[name][date]
			summary.Total += value
			summary.Series = append(summary.Series, api.MetricPoint{Day: date, Value: value})
		}
		result.Metrics[name] = summary
	}
	return result, nil
}

func parseRange(q api.DateRangeQuery) (time.Time, time.Time, error) {
	today := time.Now().UTC().Truncate(24 * time.Hour)
	from, to := today.AddDate(0, 0, -(maxRangeDaysDefault-1)), today
	var err error
	if q.From != "" {
		from, err = time.Parse(time.DateOnly, q.From)
		if err != nil {
			return time.Time{}, time.Time{}, errors.New("from must be YYYY-MM-DD")
		}
	}
	if q.To != "" {
		to, err = time.Parse(time.DateOnly, q.To)
		if err != nil {
			return time.Time{}, time.Time{}, errors.New("to must be YYYY-MM-DD")
		}
	}
	if q.From == "" && q.To != "" {
		from = to.AddDate(0, 0, -(maxRangeDaysDefault - 1))
	}
	if from.After(to) {
		return time.Time{}, time.Time{}, errors.New("from must be on or before to")
	}
	if to.Sub(from) >= time.Duration(maxRangeDays)*24*time.Hour {
		return time.Time{}, time.Time{}, errors.New("date range must not exceed 366 days")
	}
	return from.UTC(), to.UTC(), nil
}

const maxRangeDaysDefault = 30

func allMetricNames() []string {
	names := []string{
		metricUserRegistered,
		metricEmailSent,
		metricEmailFailed,
		metricEmailOpened,
		metricJobsMatched,
		metricSubscriptionCreated,
		metricPaymentCompleted,
		metricPaymentFailed,
		metricPaymentAbandoned,
		metricRevenueMillimes,
		metricFirstCV,
		metricFirstPreferences,
		metricFirstApplication,
		metricReplies,
	}
	sort.Strings(names)
	return names
}

func badRequest(message string) *models.ApiError {
	return &models.ApiError{Code: http.StatusBadRequest, Error: errors.New(message)}
}

func internalError(operation string, err error) *models.ApiError {
	utils.Logger.Error(operation+" failed", zap.Error(err))
	return &models.ApiError{Code: http.StatusInternalServerError, Error: errors.New("internal server error")}
}
