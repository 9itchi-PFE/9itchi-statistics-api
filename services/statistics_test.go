package services

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"9itchi-statistics-api/core"
	"9itchi-statistics-api/models/api"
	"9itchi-statistics-api/models/db"
	"9itchi-statistics-api/services/mocks"

	"github.com/stretchr/testify/require"
)

func TestRecordEventMapsAndIncrements(t *testing.T) {
	at := time.Date(2026, 1, 2, 1, 0, 0, 0, time.FixedZone("offset", 2*60*60))
	repo := &mocks.StatisticsRepository{
		IncrementFunc: func(_ context.Context, name string, day time.Time) (*db.Metric, error) {
			require.Equal(t, "email_sent", name)
			require.Equal(t, "2026-01-01", day.Format(time.DateOnly))
			return &db.Metric{Name: name, Day: day, Value: 7}, nil
		},
	}
	result, apiErr := NewStatisticsService(repo).RecordEvent(context.Background(), api.EventRequest{Type: core.EventEmailSent, TS: &at})
	require.Nil(t, apiErr)
	require.Equal(t, int64(7), result.Value)
	require.Equal(t, "email_sent", result.Name)
}

func TestRecordEventRejectsUnknownTypeAndHidesRepositoryErrors(t *testing.T) {
	svc := NewStatisticsService(&mocks.StatisticsRepository{})
	_, apiErr := svc.RecordEvent(context.Background(), api.EventRequest{Type: "unknown"})
	require.Equal(t, http.StatusBadRequest, apiErr.Code)

	repo := &mocks.StatisticsRepository{
		IncrementFunc: func(context.Context, string, time.Time) (*db.Metric, error) {
			return nil, errors.New("database details")
		},
	}
	_, apiErr = NewStatisticsService(repo).RecordEvent(context.Background(), api.EventRequest{Type: core.EventEmailSent})
	require.Equal(t, http.StatusInternalServerError, apiErr.Code)
	require.Equal(t, "internal server error", apiErr.Error.Error())
}

func TestConsumeEventRejectsMalformedTimestamp(t *testing.T) {
	svc := NewStatisticsService(&mocks.StatisticsRepository{})
	require.Error(t, svc.ConsumeEvent(context.Background(), core.EventEmailSent, map[string]any{"ts": 123}))
	require.Error(t, svc.ConsumeEvent(context.Background(), core.EventEmailSent, map[string]any{"ts": "not-a-time"}))
}

func TestDashboardProducesDenseDailySeriesAndValidatesRange(t *testing.T) {
	repo := &mocks.StatisticsRepository{
		ListFunc: func(_ context.Context, from, to time.Time) ([]db.Metric, error) {
			require.Equal(t, "2026-01-01", from.Format(time.DateOnly))
			require.Equal(t, "2026-01-03", to.Format(time.DateOnly))
			return []db.Metric{{Name: "user_registered", Day: from, Value: 2}}, nil
		},
	}
	svc := NewStatisticsService(repo)
	result, apiErr := svc.Registrations(context.Background(), api.DateRangeQuery{From: "2026-01-01", To: "2026-01-03"})
	require.Nil(t, apiErr)
	summary := result.Metrics["user_registered"]
	require.Equal(t, int64(2), summary.Total)
	require.Len(t, summary.Series, 3)
	require.Equal(t, int64(0), summary.Series[2].Value)

	_, apiErr = svc.Registrations(context.Background(), api.DateRangeQuery{From: "2026-02-02", To: "2026-01-01"})
	require.Equal(t, http.StatusBadRequest, apiErr.Code)
	_, apiErr = svc.Registrations(context.Background(), api.DateRangeQuery{From: "bad"})
	require.Equal(t, http.StatusBadRequest, apiErr.Code)
}

func TestCompletedPaymentAlsoCountsWhatItBrought(t *testing.T) {
	type added struct {
		name   string
		day    string
		amount int64
	}
	var counted []string
	var sums []added
	repo := &mocks.StatisticsRepository{
		IncrementFunc: func(_ context.Context, name string, day time.Time) (*db.Metric, error) {
			counted = append(counted, name)
			return &db.Metric{Name: name, Day: day, Value: 1}, nil
		},
		AddFunc: func(_ context.Context, name string, day time.Time, amount int64) (*db.Metric, error) {
			sums = append(sums, added{name, day.UTC().Format(time.DateOnly), amount})
			return &db.Metric{Name: name, Day: day, Value: amount}, nil
		},
	}
	svc := NewStatisticsService(repo)
	ctx := context.Background()

	// As it arrives from RabbitMQ: a JSON number, with the day of the event.
	require.NoError(t, svc.ConsumeEvent(ctx, core.EventPaymentCompleted, map[string]any{"amount_millimes": float64(35000), "ts": "2026-11-20T10:00:00Z"}))
	// A payment a code covered entirely brings nothing; another event with an amount is not revenue.
	require.NoError(t, svc.ConsumeEvent(ctx, core.EventPaymentCompleted, map[string]any{"amount_millimes": float64(0)}))
	require.NoError(t, svc.ConsumeEvent(ctx, core.EventPaymentCompleted, map[string]any{}))
	require.NoError(t, svc.ConsumeEvent(ctx, core.EventEmailSent, map[string]any{"amount_millimes": float64(999)}))

	require.Equal(t, []string{"payment_completed", "payment_completed", "payment_completed", "email_sent"}, counted)
	require.Equal(t, []added{{"revenue_millimes", "2026-11-20", 35000}}, sums)

	repo.AddFunc = func(context.Context, string, time.Time, int64) (*db.Metric, error) { return nil, errors.New("db down") }
	require.Error(t, svc.ConsumeEvent(ctx, core.EventPaymentCompleted, map[string]any{"amount_millimes": int64(1000)}), "asked again by the broker")
}

func TestRevenueAndOverviewCarryTheSum(t *testing.T) {
	day := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	repo := &mocks.StatisticsRepository{ListFunc: func(context.Context, time.Time, time.Time) ([]db.Metric, error) {
		return []db.Metric{{Name: "revenue_millimes", Day: day, Value: 70000}, {Name: "payment_completed", Day: day, Value: 2}}, nil
	}}
	svc := NewStatisticsService(repo)
	q := api.DateRangeQuery{From: "2026-11-19", To: "2026-11-21"}
	rev, apiErr := svc.Revenue(context.Background(), q)
	require.Nil(t, apiErr)
	require.Equal(t, int64(70000), rev.Metrics["revenue_millimes"].Total)
	require.Equal(t, int64(2), rev.Metrics["payment_completed"].Total)
	all, apiErr := svc.Overview(context.Background(), q)
	require.Nil(t, apiErr)
	require.Equal(t, int64(70000), all.Metrics["revenue_millimes"].Total)
}

// The steps between signing up and subscribing: each « first time » event counts one student for its day, whether
// it is read from the queue or posted, and the dashboard carries the three figures.
func TestFirstTimeEventsCountStudents(t *testing.T) {
	counted := map[string]int{}
	repo := &mocks.StatisticsRepository{
		IncrementFunc: func(_ context.Context, name string, day time.Time) (*db.Metric, error) {
			counted[name]++
			return &db.Metric{Name: name, Day: day, Value: int64(counted[name])}, nil
		},
	}
	svc := NewStatisticsService(repo)
	for event, metric := range map[string]string{
		core.EventCVFirstImported: "first_cv", core.EventPreferencesFirstSaved: "first_preferences", core.EventApplicationFirstSent: "first_application",
	} {
		require.NoError(t, svc.ConsumeEvent(context.Background(), event, map[string]any{"user_id": "u-1"}))
		res, apiErr := svc.RecordEvent(context.Background(), api.EventRequest{Type: event})
		require.Nil(t, apiErr)
		require.Equal(t, metric, res.Name)
		require.Equal(t, 2, counted[metric])
		require.Contains(t, CountedEvents, event, "the queue is bound to it")
		require.Contains(t, allMetricNames(), metric)
	}
	require.Len(t, counted, 3, "nothing else is counted for them")
}

type countingTx struct{ calls int }

func (c *countingTx) WithTx(ctx context.Context, fn func(context.Context) error) error {
	c.calls++
	return fn(ctx)
}

func TestAnEventDeliveredTwiceIsCountedOnce(t *testing.T) {
	var counted []string
	var sums []int64
	repo := &mocks.StatisticsRepository{
		IncrementFunc: func(_ context.Context, name string, day time.Time) (*db.Metric, error) {
			counted = append(counted, name)
			return &db.Metric{Name: name, Day: day, Value: 1}, nil
		},
		AddFunc: func(_ context.Context, name string, day time.Time, amount int64) (*db.Metric, error) {
			sums = append(sums, amount)
			return &db.Metric{Name: name, Day: day, Value: amount}, nil
		},
	}
	tx := &countingTx{}
	svc := NewStatisticsService(repo, WithTransactor(tx))
	ctx := context.Background()
	paid := map[string]any{core.EventIDKey: "evt-1", "amount_millimes": float64(35000)}

	require.NoError(t, svc.ConsumeEvent(ctx, core.EventPaymentCompleted, paid))
	require.NoError(t, svc.ConsumeEvent(ctx, core.EventPaymentCompleted, paid), "a replay is not an error")
	require.Equal(t, []string{"payment_completed"}, counted, "counted once")
	require.Equal(t, []int64{35000}, sums, "its amount added once")
	require.Equal(t, 2, tx.calls, "each delivery in its own transaction")

	require.NoError(t, svc.ConsumeEvent(ctx, core.EventPaymentCompleted, map[string]any{core.EventIDKey: "evt-2"}))
	require.NoError(t, svc.ConsumeEvent(ctx, core.EventPaymentCompleted, map[string]any{}), "an event without an id is counted")
	require.Len(t, counted, 3)

	repo.ClaimErr = errors.New("db down")
	require.Error(t, svc.ConsumeEvent(ctx, core.EventEmailSent, map[string]any{core.EventIDKey: "evt-3"}), "asked again by the broker")
	require.Len(t, counted, 3)
}

func TestRepliesAreCounted(t *testing.T) {
	var counted []string
	repo := &mocks.StatisticsRepository{IncrementFunc: func(_ context.Context, name string, day time.Time) (*db.Metric, error) {
		counted = append(counted, name)
		return &db.Metric{Name: name, Day: day, Value: 1}, nil
	}}
	require.NoError(t, NewStatisticsService(repo).ConsumeEvent(context.Background(), core.EventApplicationReplied, map[string]any{"user_id": "u1"}))
	require.Equal(t, []string{"replies"}, counted)
	require.Contains(t, CountedEvents, core.EventApplicationReplied)
	require.Contains(t, allMetricNames(), "replies")
}

func TestFailedPaymentCountsStageAndReason(t *testing.T) {
	var counted []string
	type failure struct{ day, stage, reason, code string }
	var failures []failure
	repo := &mocks.StatisticsRepository{
		IncrementFunc: func(_ context.Context, name string, day time.Time) (*db.Metric, error) {
			counted = append(counted, name)
			return &db.Metric{Name: name, Day: day, Value: 1}, nil
		},
		AddFailureFunc: func(_ context.Context, day time.Time, stage, reason, code string) error {
			failures = append(failures, failure{day.UTC().Format(time.DateOnly), stage, reason, code})
			return nil
		},
	}
	tx := &countingTx{}
	svc := NewStatisticsService(repo, WithTransactor(tx))
	ctx := context.Background()

	body := map[string]any{core.EventIDKey: "evt-f1", "user_id": "u-1", "stage": "return_failed", "reason": "declined", "code": "-2007", "ts": "2026-11-20T10:00:00Z"}
	require.NoError(t, svc.ConsumeEvent(ctx, core.EventPaymentFailed, body))
	require.NoError(t, svc.ConsumeEvent(ctx, core.EventPaymentFailed, body), "a replay adds nothing")
	require.NoError(t, svc.ConsumeEvent(ctx, core.EventPaymentFailed, map[string]any{"stage": "<script>", "reason": 3}))
	_, apiErr := svc.RecordEvent(ctx, api.EventRequest{Type: core.EventPaymentFailed})
	require.Nil(t, apiErr)

	require.Equal(t, []string{"payment_failed", "payment_failed", "payment_failed"}, counted)
	require.Len(t, failures, 3)
	require.Equal(t, failure{"2026-11-20", "return_failed", "declined", "-2007"}, failures[0])
	require.Equal(t, "unknown", failures[1].stage)
	require.Equal(t, "unknown", failures[1].reason)
	require.Equal(t, "unknown", failures[2].stage)
	require.Contains(t, CountedEvents, core.EventPaymentFailed)
	require.Contains(t, allMetricNames(), "payment_failed")

	repo.AddFailureFunc = func(context.Context, time.Time, string, string, string) error { return errors.New("db down") }
	require.Error(t, svc.ConsumeEvent(ctx, core.EventPaymentFailed, map[string]any{}), "asked again by the broker")
	_, apiErr = svc.RecordEvent(ctx, api.EventRequest{Type: core.EventPaymentFailed})
	require.Equal(t, http.StatusInternalServerError, apiErr.Code)
}

func TestPaymentsReportZeroFillsAndRates(t *testing.T) {
	d := func(s string) time.Time { v, _ := time.Parse(time.DateOnly, s); return v }
	repo := &mocks.StatisticsRepository{
		ListFunc: func(context.Context, time.Time, time.Time) ([]db.Metric, error) {
			return []db.Metric{
				{Name: "payment_completed", Day: d("2026-01-01"), Value: 3},
				{Name: "payment_failed", Day: d("2026-01-03"), Value: 1},
				{Name: "payment_abandoned", Day: d("2026-01-03"), Value: 2},
				{Name: "email_sent", Day: d("2026-01-02"), Value: 9},
			}, nil
		},
		FailuresFunc: func(context.Context, time.Time, time.Time) ([]db.PaymentFailure, error) {
			return []db.PaymentFailure{{Stage: "checkout_error", Reason: "declined", Code: "140", Count: 1}, {Stage: "webhook", Reason: "declined", Code: "140", Count: 2}, {Stage: "webhook", Reason: "declined", Code: "-2", Count: 2}, {Stage: "webhook", Reason: "provider_error", Count: 1}}, nil
		},
	}
	svc := NewStatisticsService(repo)
	res, apiErr := svc.Payments(context.Background(), api.DateRangeQuery{From: "2026-01-01", To: "2026-01-03"})
	require.Nil(t, apiErr)
	require.Equal(t, int64(3), res.Completed)
	require.Equal(t, int64(1), res.Failed)
	require.Equal(t, int64(2), res.Abandoned, "left out of the rate")
	require.InDelta(t, 0.75, *res.SuccessRate, 1e-9)
	require.Equal(t, []api.PaymentDay{{Day: "2026-01-01", Completed: 3}, {Day: "2026-01-02"}, {Day: "2026-01-03", Failed: 1, Abandoned: 2}}, res.Days)
	require.Equal(t, []api.PaymentStageCount{{Stage: "webhook", Count: 5}, {Stage: "checkout_error", Count: 1}}, res.ByStage)
	require.Equal(t, []api.PaymentReasonCount{{Reason: "declined", Count: 5}, {Reason: "provider_error", Count: 1}}, res.ByReason)
	require.Equal(t, []api.PaymentCodeCount{{Code: "140", Count: 3}, {Code: "-2", Count: 2}}, res.ByCode, "no empty code")

	repo.ListFunc = func(context.Context, time.Time, time.Time) ([]db.Metric, error) { return nil, nil }
	repo.FailuresFunc = nil
	res, apiErr = svc.Payments(context.Background(), api.DateRangeQuery{From: "2026-01-01", To: "2026-01-01"})
	require.Nil(t, apiErr)
	require.Nil(t, res.SuccessRate, "no payment, no rate")
	require.NotNil(t, res.ByStage)
	require.NotNil(t, res.ByReason)
	require.NotNil(t, res.ByCode)

	_, apiErr = svc.Payments(context.Background(), api.DateRangeQuery{From: "bad"})
	require.Equal(t, http.StatusBadRequest, apiErr.Code)
	repo.FailuresFunc = func(context.Context, time.Time, time.Time) ([]db.PaymentFailure, error) { return nil, errors.New("x") }
	_, apiErr = svc.Payments(context.Background(), api.DateRangeQuery{})
	require.Equal(t, http.StatusInternalServerError, apiErr.Code)
}

func TestAbandonedPaymentIsNotAFailure(t *testing.T) {
	var counted []string
	var failures int
	repo := &mocks.StatisticsRepository{
		IncrementFunc: func(_ context.Context, name string, day time.Time) (*db.Metric, error) {
			counted = append(counted, name)
			return &db.Metric{Name: name, Day: day, Value: 1}, nil
		},
		AddFailureFunc: func(context.Context, time.Time, string, string, string) error { failures++; return nil },
	}
	svc := NewStatisticsService(repo)
	ctx := context.Background()
	require.NoError(t, svc.ConsumeEvent(ctx, core.EventPaymentFailed, map[string]any{"stage": "pending_timeout", "reason": "abandoned"}))
	require.Equal(t, []string{"payment_abandoned"}, counted)
	require.Zero(t, failures, "no failure row")
	require.Contains(t, allMetricNames(), "payment_abandoned")

	repo.IncrementFunc = func(context.Context, string, time.Time) (*db.Metric, error) { return nil, errors.New("db down") }
	require.Error(t, svc.ConsumeEvent(ctx, core.EventPaymentFailed, map[string]any{"reason": "abandoned"}))
}

func TestDeclineCodeIsValidated(t *testing.T) {
	var codes []string
	repo := &mocks.StatisticsRepository{
		IncrementFunc: func(_ context.Context, name string, day time.Time) (*db.Metric, error) {
			return &db.Metric{Name: name, Day: day, Value: 1}, nil
		},
		AddFailureFunc: func(_ context.Context, _ time.Time, _, _, code string) error { codes = append(codes, code); return nil },
	}
	svc := NewStatisticsService(repo)
	for _, c := range []any{"140", "-2007", "1234567", "12a", "", nil, 140, "1 OR 1"} {
		require.NoError(t, svc.ConsumeEvent(context.Background(), core.EventPaymentFailed, map[string]any{"stage": "webhook", "reason": "declined", "code": c}))
	}
	require.Equal(t, []string{"140", "-2007", "", "", "", "", "", ""}, codes)
}
