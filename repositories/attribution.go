package repositories

import (
	"context"
	"errors"
	"time"

	"9itchi-statistics-api/models/db"

	"github.com/jackc/pgx/v5"
)

// Steps a student reaches once (the columns of students); the names never come from a request.
const (
	StepFirstCV          = "first_cv"
	StepFirstApplication = "first_application"
)

var stepColumns = map[string]string{
	StepFirstCV:          "first_cv_day",
	StepFirstApplication: "first_application_day",
}

// maxSources bounds the distinct sources: past it a new one is stored as "other", so a flood of made-up tags
// cannot grow the tables without end.
const maxSources = 50

// UnknownSource is the source of a student whose registration carried no first touch (or was never seen).
const UnknownSource = "unknown"

// AttributionRepository is the only layer that touches PostgreSQL for the attribution tables.
type AttributionRepository interface {
	// RegisterStudent records the registration and the source of a student, once: fresh is false when the student
	// was already registered (nothing changes). source is the label kept, "other" past the bound.
	RegisterStudent(ctx context.Context, userID, source string, day time.Time) (kept string, fresh bool, err error)
	// MarkStep records the day a student first did a step (StepFirstCV, StepFirstApplication). fresh is false when
	// it was already recorded. source is the student's source, UnknownSource when not known.
	MarkStep(ctx context.Context, userID, step string, day time.Time) (source string, fresh bool, err error)
	// RecordPayment adds a completed payment of amount millimes (> 0) to the student and returns their source.
	RecordPayment(ctx context.Context, userID string, day time.Time, amount int64) (source string, err error)
	// SourceOf is the source of a student, UnknownSource when not known.
	SourceOf(ctx context.Context, userID string) (string, error)
	// AddSource adds to the daily counter of a source.
	AddSource(ctx context.Context, source, name string, day time.Time, amount int64) error
	// AddPeriod records a subscription period of a student (the same period twice is one).
	AddPeriod(ctx context.Context, userID string, from, to time.Time) error
	SourceMetrics(ctx context.Context, from, to time.Time) ([]db.SourceMetric, error)
	// Funnel is the cohort of each source: students registered from..to (days).
	Funnel(ctx context.Context, from, to time.Time) ([]db.FunnelRow, error)
	// ActiveSubscriptions counts, for each day from..to, the students covered at the end of that UTC day.
	ActiveSubscriptions(ctx context.Context, from, to time.Time) ([]db.DayCount, error)
	// ActiveNow counts the students covered right now.
	ActiveNow(ctx context.Context) (int64, error)
	// Detach cuts the link between a deleted account and its numbers: the id is replaced by a random one, the
	// counts stay.
	Detach(ctx context.Context, userID string) error
}

type attributionRepository struct {
	store *Store
}

func NewAttributionRepository(store *Store) AttributionRepository {
	return &attributionRepository{store: store}
}

func dateOf(t time.Time) string { return t.UTC().Format(time.DateOnly) }

func (r *attributionRepository) RegisterStudent(ctx context.Context, userID, source string, day time.Time) (string, bool, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	var kept string
	err := r.store.Conn(ctx).QueryRow(ctx, `
		INSERT INTO students (user_id, source, registered_day)
		SELECT $1::uuid,
		  CASE WHEN EXISTS (SELECT 1 FROM students WHERE source = $2) OR (SELECT count(DISTINCT source) FROM students) < $4 THEN $2 ELSE 'other' END,
		  $3::date
		ON CONFLICT (user_id) DO UPDATE SET source = EXCLUDED.source, registered_day = EXCLUDED.registered_day
		  WHERE students.registered_day IS NULL
		RETURNING source`, userID, source, dateOf(day), maxSources).Scan(&kept)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, MapError(err)
	}
	return kept, true, nil
}

func (r *attributionRepository) MarkStep(ctx context.Context, userID, step string, day time.Time) (string, bool, error) {
	column, ok := stepColumns[step]
	if !ok {
		return "", false, errors.New("unknown step")
	}
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	var source *string
	// column comes from stepColumns above, never from the request.
	err := r.store.Conn(ctx).QueryRow(ctx, `
		INSERT INTO students (user_id, `+column+`) VALUES ($1::uuid, $2::date)
		ON CONFLICT (user_id) DO UPDATE SET `+column+` = EXCLUDED.`+column+` WHERE students.`+column+` IS NULL
		RETURNING source`, userID, dateOf(day)).Scan(&source)
	if errors.Is(err, pgx.ErrNoRows) {
		known, err := r.SourceOf(ctx, userID)
		return known, false, err
	}
	if err != nil {
		return "", false, MapError(err)
	}
	return orUnknown(source), true, nil
}

func (r *attributionRepository) RecordPayment(ctx context.Context, userID string, day time.Time, amount int64) (string, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	var source *string
	err := r.store.Conn(ctx).QueryRow(ctx, `
		INSERT INTO students (user_id, first_paid_day, revenue_millimes) VALUES ($1::uuid, $2::date, $3)
		ON CONFLICT (user_id) DO UPDATE SET
		  first_paid_day = COALESCE(students.first_paid_day, EXCLUDED.first_paid_day),
		  revenue_millimes = students.revenue_millimes + EXCLUDED.revenue_millimes
		RETURNING source`, userID, dateOf(day), amount).Scan(&source)
	if err != nil {
		return "", MapError(err)
	}
	return orUnknown(source), nil
}

func (r *attributionRepository) SourceOf(ctx context.Context, userID string) (string, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	var source *string
	err := r.store.Conn(ctx).QueryRow(ctx, `SELECT source FROM students WHERE user_id = $1::uuid`, userID).Scan(&source)
	if errors.Is(err, pgx.ErrNoRows) {
		return UnknownSource, nil
	}
	if err != nil {
		return "", MapError(err)
	}
	return orUnknown(source), nil
}

func orUnknown(s *string) string {
	if s == nil || *s == "" {
		return UnknownSource
	}
	return *s
}

func (r *attributionRepository) AddSource(ctx context.Context, source, name string, day time.Time, amount int64) error {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	_, err := r.store.Conn(ctx).Exec(ctx, `
		INSERT INTO source_metrics (source, name, day, value) VALUES ($1, $2, $3::date, $4)
		ON CONFLICT (source, name, day) DO UPDATE SET value = source_metrics.value + EXCLUDED.value`,
		source, name, dateOf(day), amount)
	return MapError(err)
}

func (r *attributionRepository) AddPeriod(ctx context.Context, userID string, from, to time.Time) error {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	_, err := r.store.Conn(ctx).Exec(ctx, `
		INSERT INTO subscription_periods (user_id, starts_at, ends_at) VALUES ($1::uuid, $2, $3)
		ON CONFLICT DO NOTHING`, userID, from.UTC(), to.UTC())
	return MapError(err)
}

func (r *attributionRepository) SourceMetrics(ctx context.Context, from, to time.Time) ([]db.SourceMetric, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	rows, err := r.store.Conn(ctx).Query(ctx, `
		SELECT source, name, day, value FROM source_metrics
		WHERE day >= $1::date AND day <= $2::date
		ORDER BY source, name, day`, dateOf(from), dateOf(to))
	if err != nil {
		return nil, MapError(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByName[db.SourceMetric])
	return out, MapError(err)
}

func (r *attributionRepository) Funnel(ctx context.Context, from, to time.Time) ([]db.FunnelRow, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	rows, err := r.store.Conn(ctx).Query(ctx, `
		SELECT source,
		  count(*) AS registered,
		  count(first_cv_day) AS first_cv,
		  count(first_application_day) AS first_application,
		  count(first_paid_day) AS paid,
		  COALESCE(sum(revenue_millimes), 0)::bigint AS revenue_millimes
		FROM students
		WHERE registered_day >= $1::date AND registered_day <= $2::date
		GROUP BY source
		ORDER BY count(*) DESC, source`, dateOf(from), dateOf(to))
	if err != nil {
		return nil, MapError(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByName[db.FunnelRow])
	return out, MapError(err)
}

func (r *attributionRepository) ActiveSubscriptions(ctx context.Context, from, to time.Time) ([]db.DayCount, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	rows, err := r.store.Conn(ctx).Query(ctx, `
		SELECT d::date AS day, count(DISTINCT p.user_id)::bigint AS value
		FROM generate_series($1::date::timestamp, $2::date::timestamp, interval '1 day') AS d
		LEFT JOIN subscription_periods p
		  ON p.starts_at < ((d::date + 1)::timestamp AT TIME ZONE 'UTC')
		 AND p.ends_at >= ((d::date + 1)::timestamp AT TIME ZONE 'UTC')
		GROUP BY d ORDER BY d`, dateOf(from), dateOf(to))
	if err != nil {
		return nil, MapError(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByName[db.DayCount])
	return out, MapError(err)
}

func (r *attributionRepository) ActiveNow(ctx context.Context) (int64, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	var n int64
	err := r.store.Conn(ctx).QueryRow(ctx, `SELECT count(DISTINCT user_id) FROM subscription_periods WHERE starts_at <= now() AND ends_at > now()`).Scan(&n)
	return n, MapError(err)
}

func (r *attributionRepository) Detach(ctx context.Context, userID string) error {
	return r.store.WithTx(ctx, func(ctx context.Context) error {
		ctx, cancel := QueryTimeout(ctx)
		defer cancel()
		// One new id for both tables, so a student with two periods still counts once.
		_, err := r.store.Conn(ctx).Exec(ctx, `
			WITH fresh AS (SELECT gen_random_uuid() AS id),
			s AS (UPDATE students SET user_id = (SELECT id FROM fresh) WHERE user_id = $1::uuid RETURNING 1)
			UPDATE subscription_periods SET user_id = (SELECT id FROM fresh) WHERE user_id = $1::uuid`, userID)
		return MapError(err)
	})
}
