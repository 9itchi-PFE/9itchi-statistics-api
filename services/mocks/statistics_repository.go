package mocks

import (
	"context"
	"time"

	"9itchi-statistics-api/models/db"
)

type StatisticsRepository struct {
	IncrementFunc func(context.Context, string, time.Time) (*db.Metric, error)
	AddFunc       func(context.Context, string, time.Time, int64) (*db.Metric, error)
	ListFunc      func(context.Context, time.Time, time.Time) ([]db.Metric, error)
	// AddFailureFunc and FailuresFunc default to doing nothing / no rows.
	AddFailureFunc func(context.Context, time.Time, string, string, string) error
	FailuresFunc   func(context.Context, time.Time, time.Time) ([]db.PaymentFailure, error)
	// Claimed are the event ids already counted; ClaimErr fails every claim.
	Claimed  map[string]bool
	ClaimErr error
}

func (m *StatisticsRepository) Claim(_ context.Context, id string) (bool, error) {
	if m.ClaimErr != nil {
		return false, m.ClaimErr
	}
	if m.Claimed == nil {
		m.Claimed = map[string]bool{}
	}
	if m.Claimed[id] {
		return false, nil
	}
	m.Claimed[id] = true
	return true, nil
}

func (m *StatisticsRepository) Increment(ctx context.Context, name string, day time.Time) (*db.Metric, error) {
	return m.IncrementFunc(ctx, name, day)
}

func (m *StatisticsRepository) List(ctx context.Context, from, to time.Time) ([]db.Metric, error) {
	return m.ListFunc(ctx, from, to)
}

func (m *StatisticsRepository) Add(ctx context.Context, name string, day time.Time, amount int64) (*db.Metric, error) {
	if m.AddFunc == nil {
		return &db.Metric{Name: name, Day: day, Value: amount}, nil
	}
	return m.AddFunc(ctx, name, day, amount)
}

func (m *StatisticsRepository) AddFailure(ctx context.Context, day time.Time, stage, reason, code string) error {
	if m.AddFailureFunc == nil {
		return nil
	}
	return m.AddFailureFunc(ctx, day, stage, reason, code)
}

func (m *StatisticsRepository) Failures(ctx context.Context, from, to time.Time) ([]db.PaymentFailure, error) {
	if m.FailuresFunc == nil {
		return nil, nil
	}
	return m.FailuresFunc(ctx, from, to)
}
