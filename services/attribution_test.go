package services

import (
	"context"
	"testing"
	"time"

	"9itchi-statistics-api/core"
	"9itchi-statistics-api/models/api"
	"9itchi-statistics-api/models/db"
	"9itchi-statistics-api/repositories"
	"9itchi-statistics-api/services/mocks"

	"github.com/stretchr/testify/require"
)

const (
	student1 = "11111111-1111-4111-8111-111111111111"
	student2 = "22222222-2222-4222-8222-222222222222"
)

// memAttribution keeps the attribution tables in memory: just enough to follow events through the service.
type memAttribution struct {
	source   map[string]string
	steps    map[string]bool
	counters map[string]int64
	periods  []time.Time
	erased   []string
}

func newMemAttribution() *memAttribution {
	return &memAttribution{source: map[string]string{}, steps: map[string]bool{}, counters: map[string]int64{}}
}

func (m *memAttribution) RegisterStudent(_ context.Context, id, source string, _ time.Time) (string, bool, error) {
	if _, done := m.source[id]; done {
		return "", false, nil
	}
	m.source[id] = source
	return source, true, nil
}

func (m *memAttribution) MarkStep(_ context.Context, id, step string, _ time.Time) (string, bool, error) {
	src, _ := m.SourceOf(context.Background(), id)
	if m.steps[id+step] {
		return src, false, nil
	}
	m.steps[id+step] = true
	return src, true, nil
}

func (m *memAttribution) RecordPayment(ctx context.Context, id string, _ time.Time, _ int64) (string, error) {
	return m.SourceOf(ctx, id)
}

func (m *memAttribution) SourceOf(_ context.Context, id string) (string, error) {
	if s, ok := m.source[id]; ok {
		return s, nil
	}
	return repositories.UnknownSource, nil
}

func (m *memAttribution) AddSource(_ context.Context, source, name string, _ time.Time, amount int64) error {
	m.counters[source+"/"+name] += amount
	return nil
}

func (m *memAttribution) AddPeriod(_ context.Context, _ string, from, to time.Time) error {
	m.periods = append(m.periods, from, to)
	return nil
}

func (m *memAttribution) SourceMetrics(context.Context, time.Time, time.Time) ([]db.SourceMetric, error) {
	return nil, nil
}
func (m *memAttribution) Funnel(context.Context, time.Time, time.Time) ([]db.FunnelRow, error) {
	return nil, nil
}
func (m *memAttribution) ActiveSubscriptions(context.Context, time.Time, time.Time) ([]db.DayCount, error) {
	return nil, nil
}
func (m *memAttribution) ActiveNow(context.Context) (int64, error) { return 0, nil }
func (m *memAttribution) Detach(_ context.Context, id string) error {
	m.erased = append(m.erased, id)
	return nil
}

func attributedService(attr *memAttribution) StatisticsService {
	repo := &mocks.StatisticsRepository{
		IncrementFunc: func(_ context.Context, name string, day time.Time) (*db.Metric, error) {
			return &db.Metric{Name: name, Day: day, Value: 1}, nil
		},
	}
	return NewStatisticsService(repo, WithAttribution(attr))
}

func TestSourceOf(t *testing.T) {
	touch := func(m map[string]any) map[string]any { return map[string]any{"first_touch": m} }
	tests := []struct {
		name    string
		payload map[string]any
		want    string
	}{
		{"an old event has no first touch", map[string]any{"user_id": student1}, "unknown"},
		{"an empty first touch", touch(map[string]any{}), "unknown"},
		{"landing only is a direct visit", touch(map[string]any{"landing": "/"}), "direct"},
		{"a referrer host", touch(map[string]any{"referrer": "www.chatgpt.com", "landing": "/"}), "chatgpt"},
		{"a search engine in any country", touch(map[string]any{"referrer": "www.google.com.tn"}), "google"},
		{"an unknown host is kept", touch(map[string]any{"referrer": "blog.example.org"}), "blog.example.org"},
		{"the campaign tag wins over the referrer", touch(map[string]any{"utm_source": "newsletter", "referrer": "mail.google.com"}), "newsletter"},
		{"chatgpt tags its links with its own host", touch(map[string]any{"utm_source": "chatgpt-com", "referrer": "chatgpt.com"}), "chatgpt"},
		{"a tag that is not a tag is ignored", touch(map[string]any{"utm_source": "a b;drop", "referrer": "t.co"}), "twitter"},
		{"nothing valid but there was a touch", touch(map[string]any{"referrer": "https://x/y", "landing": "/"}), "direct"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, sourceOf(tt.payload))
		})
	}
}

func TestConsumeFollowsAStudentBySource(t *testing.T) {
	ctx := context.Background()
	attr := newMemAttribution()
	svc := attributedService(attr)
	consume := func(id, event string, payload map[string]any) {
		payload[core.EventIDKey] = id
		require.NoError(t, svc.ConsumeEvent(ctx, event, payload))
	}

	consume("m1", core.EventUserRegistered, map[string]any{"user_id": student1, "first_touch": map[string]any{"referrer": "chatgpt.com", "landing": "/"}})
	consume("m2", core.EventUserRegistered, map[string]any{"user_id": student2})
	consume("m3", core.EventCVFirstImported, map[string]any{"user_id": student1})
	consume("m4", core.EventApplicationFirstSent, map[string]any{"user_id": student1})
	consume("m5", core.EventPreferencesFirstSaved, map[string]any{"user_id": student1})
	consume("m6", core.EventPaymentCompleted, map[string]any{"user_id": student1, "amount_millimes": float64(30000)})
	consume("m7", core.EventSubscriptionCreated, map[string]any{"user_id": student1, "period_start": "2026-12-01T10:00:00Z", "period_end": "2026-12-31T10:00:00Z"})
	consume("m8", core.EventCVFirstImported, map[string]any{"user_id": "not-a-uuid"})

	require.Equal(t, map[string]int64{
		"chatgpt/user_registered":      1,
		"unknown/user_registered":      1,
		"chatgpt/first_cv":             1,
		"chatgpt/first_application":    1,
		"chatgpt/first_preferences":    1,
		"chatgpt/payment_completed":    1,
		"chatgpt/revenue_millimes":     30000,
		"chatgpt/subscription_created": 1,
	}, attr.counters)
	require.Len(t, attr.periods, 2)
	require.Equal(t, "2026-12-31T10:00:00Z", attr.periods[1].Format(time.RFC3339))
}

func TestConsumeReplayAndRepeatsCountOnce(t *testing.T) {
	ctx := context.Background()
	attr := newMemAttribution()
	repo := &mocks.StatisticsRepository{IncrementFunc: func(_ context.Context, name string, day time.Time) (*db.Metric, error) {
		return &db.Metric{Name: name, Day: day}, nil
	}}
	svc := NewStatisticsService(repo, WithAttribution(attr))

	event := map[string]any{core.EventIDKey: "same-message", "user_id": student1, "first_touch": map[string]any{"referrer": "google.com"}}
	require.NoError(t, svc.ConsumeEvent(ctx, core.EventUserRegistered, event))
	require.NoError(t, svc.ConsumeEvent(ctx, core.EventUserRegistered, event))
	require.Equal(t, int64(1), attr.counters["google/user_registered"], "the same message is claimed once")

	// Another message about the same student (a publisher retry) neither re-registers nor changes the source.
	require.NoError(t, svc.ConsumeEvent(ctx, core.EventUserRegistered, map[string]any{core.EventIDKey: "other", "user_id": student1, "first_touch": map[string]any{"referrer": "bing.com"}}))
	require.Equal(t, int64(1), attr.counters["google/user_registered"])
	require.Zero(t, attr.counters["bing/user_registered"])

	require.NoError(t, svc.ConsumeEvent(ctx, core.EventCVFirstImported, map[string]any{core.EventIDKey: "a", "user_id": student1}))
	require.NoError(t, svc.ConsumeEvent(ctx, core.EventCVFirstImported, map[string]any{core.EventIDKey: "b", "user_id": student1}))
	require.Equal(t, int64(1), attr.counters["google/first_cv"])
}

func TestSubscriptionPeriod(t *testing.T) {
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	from, to, ok := subscriptionPeriod(map[string]any{"duration_days": float64(30)}, at)
	require.True(t, ok, "an older event: the day of the event plus its duration")
	require.Equal(t, at, from)
	require.Equal(t, at.AddDate(0, 0, 30), to)

	_, _, ok = subscriptionPeriod(map[string]any{}, at)
	require.False(t, ok)
	_, _, ok = subscriptionPeriod(map[string]any{"period_start": "2026-12-01T00:00:00Z", "period_end": "2030-12-01T00:00:00Z"}, at)
	require.False(t, ok, "a period of years is refused")
	_, _, ok = subscriptionPeriod(map[string]any{"period_start": "2026-12-10T00:00:00Z", "period_end": "2026-12-01T00:00:00Z"}, at)
	require.False(t, ok, "an end before the start is refused")
}

func TestFunnelRatesAndTotal(t *testing.T) {
	repo := &funnelRepo{rows: []db.FunnelRow{
		{Source: "google", Registered: 10, FirstCV: 5, FirstApplication: 2, Paid: 1, RevenueMillimes: 30000},
		{Source: "chatgpt", Registered: 2, FirstCV: 2, FirstApplication: 2, Paid: 1, RevenueMillimes: 30000},
	}}
	res, apiErr := NewAttributionService(repo).Funnel(context.Background(), api.DateRangeQuery{From: "2026-11-01", To: "2026-11-30"})
	require.Nil(t, apiErr)
	require.Equal(t, int64(12), res.Total.Registered)
	require.Equal(t, int64(7), res.Total.FirstCV.Count)
	require.Equal(t, int64(60000), res.Total.RevenueMillimes)
	require.InDelta(t, 0.5, *res.Sources[0].FirstCV.Rate, 1e-9)
	require.InDelta(t, 0.5, *res.Sources[1].Paid.Rate, 1e-9)

	empty, apiErr := NewAttributionService(&funnelRepo{}).Funnel(context.Background(), api.DateRangeQuery{})
	require.Nil(t, apiErr)
	require.Nil(t, empty.Total.Paid.Rate, "no registration: no rate")
	require.Empty(t, empty.Sources)

	_, apiErr = NewAttributionService(repo).Funnel(context.Background(), api.DateRangeQuery{From: "bad"})
	require.NotNil(t, apiErr)
}

type funnelRepo struct {
	memAttribution
	rows []db.FunnelRow
}

func (f *funnelRepo) Funnel(context.Context, time.Time, time.Time) ([]db.FunnelRow, error) {
	return f.rows, nil
}

func TestEraseNeedsAnId(t *testing.T) {
	attr := newMemAttribution()
	svc := NewAttributionService(attr)
	require.NotNil(t, svc.Erase(context.Background(), "nope"))
	require.Nil(t, svc.Erase(context.Background(), student1))
	require.Equal(t, []string{student1}, attr.erased)
}
