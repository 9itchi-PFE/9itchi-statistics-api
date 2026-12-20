//go:build integration

package repositories

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	sA = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	sB = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	sC = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
)

func TestStudentFollowedFromRegistrationToPayment(t *testing.T) {
	repo := NewAttributionRepository(newTestStore(t))
	ctx := context.Background()
	d1 := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	d2 := d1.AddDate(0, 0, 2)

	// The step comes before the registration (two queues): the row is made, the source follows.
	src, fresh, err := repo.MarkStep(ctx, sA, StepFirstCV, d1)
	require.NoError(t, err)
	assert.True(t, fresh)
	assert.Equal(t, UnknownSource, src)

	kept, fresh, err := repo.RegisterStudent(ctx, sA, "google", d1)
	require.NoError(t, err)
	assert.True(t, fresh)
	assert.Equal(t, "google", kept)
	_, fresh, err = repo.RegisterStudent(ctx, sA, "bing", d2)
	require.NoError(t, err)
	assert.False(t, fresh, "registered once, the source never changes")

	_, fresh, err = repo.MarkStep(ctx, sA, StepFirstCV, d2)
	require.NoError(t, err)
	assert.False(t, fresh)
	src, fresh, err = repo.MarkStep(ctx, sA, StepFirstApplication, d2)
	require.NoError(t, err)
	assert.True(t, fresh)
	assert.Equal(t, "google", src)
	_, _, err = repo.MarkStep(ctx, sA, "revenue_millimes", d2)
	assert.Error(t, err, "only the known steps")

	src, err = repo.RecordPayment(ctx, sA, d2, 30000)
	require.NoError(t, err)
	assert.Equal(t, "google", src)
	_, err = repo.RecordPayment(ctx, sA, d2.AddDate(0, 1, 0), 30000)
	require.NoError(t, err)

	_, _, err = repo.RegisterStudent(ctx, sB, "chatgpt", d1)
	require.NoError(t, err)
	// Registered in December: outside the November cohort.
	_, _, err = repo.RegisterStudent(ctx, sC, "google", d1.AddDate(0, 1, 0))
	require.NoError(t, err)

	rows, err := repo.Funnel(ctx, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "chatgpt", rows[0].Source, "same size: by name")
	assert.EqualValues(t, 1, rows[1].Registered)
	assert.EqualValues(t, 1, rows[1].FirstCV)
	assert.EqualValues(t, 1, rows[1].FirstApplication)
	assert.EqualValues(t, 1, rows[1].Paid, "a student pays once as far as the funnel goes")
	assert.EqualValues(t, 60000, rows[1].RevenueMillimes)
	assert.Equal(t, "google", rows[1].Source)
	assert.EqualValues(t, 0, rows[0].Paid)

	unknown, err := repo.SourceOf(ctx, "dddddddd-dddd-4ddd-8ddd-dddddddddddd")
	require.NoError(t, err)
	assert.Equal(t, UnknownSource, unknown)
}

func TestSourceCounters(t *testing.T) {
	repo := NewAttributionRepository(newTestStore(t))
	ctx := context.Background()
	day := time.Date(2026, 11, 3, 23, 30, 0, 0, time.FixedZone("x", -3600))
	require.NoError(t, repo.AddSource(ctx, "google", "user_registered", day, 1))
	require.NoError(t, repo.AddSource(ctx, "google", "user_registered", day, 1))
	require.NoError(t, repo.AddSource(ctx, "google", "revenue_millimes", day, 30000))

	rows, err := repo.SourceMetrics(ctx, day.UTC(), day.UTC())
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "revenue_millimes", rows[0].Name)
	assert.EqualValues(t, 30000, rows[0].Value)
	assert.EqualValues(t, 2, rows[1].Value)
	assert.Equal(t, "2026-11-04", rows[1].Day.Format(time.DateOnly), "days are UTC")
}

func TestSourcesAreBounded(t *testing.T) {
	repo := NewAttributionRepository(newTestStore(t))
	ctx := context.Background()
	day := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	for i := 0; i < maxSources; i++ {
		kept, _, err := repo.RegisterStudent(ctx, fmt.Sprintf("00000000-0000-4000-8000-%012d", i), fmt.Sprintf("s%d", i), day)
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf("s%d", i), kept)
	}
	kept, _, err := repo.RegisterStudent(ctx, "00000000-0000-4000-8000-999999999999", "one-too-many", day)
	require.NoError(t, err)
	assert.Equal(t, "other", kept)
	kept, _, err = repo.RegisterStudent(ctx, "00000000-0000-4000-8000-999999999998", "s3", day)
	require.NoError(t, err)
	assert.Equal(t, "s3", kept, "a source already there is still kept")
}

func TestActiveSubscriptionsCountEachStudentOnce(t *testing.T) {
	repo := NewAttributionRepository(newTestStore(t))
	ctx := context.Background()
	at := func(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, time.UTC) }

	// A student's monthly subscription, then a longer one taken while it still runs: they overlap.
	require.NoError(t, repo.AddPeriod(ctx, sA, at(1, 10), at(31, 10)))
	require.NoError(t, repo.AddPeriod(ctx, sA, at(1, 10), at(31, 10)), "the same period twice is one")
	require.NoError(t, repo.AddPeriod(ctx, sA, at(10, 8), at(31, 10).AddDate(1, 0, 0)))
	require.NoError(t, repo.AddPeriod(ctx, sB, at(5, 9), at(8, 9)))

	days, err := repo.ActiveSubscriptions(ctx, at(1, 0), at(10, 0))
	require.NoError(t, err)
	require.Len(t, days, 10)
	got := map[int]int64{}
	for _, d := range days {
		got[d.Day.Day()] = d.Value
	}
	assert.EqualValues(t, 1, got[1], "active at the end of the day it started")
	assert.EqualValues(t, 2, got[5])
	assert.EqualValues(t, 2, got[7])
	assert.EqualValues(t, 1, got[8], "B's period ended during the 8th")
	assert.EqualValues(t, 1, got[10], "overlapping periods: still one student")
}

func TestActiveNow(t *testing.T) {
	repo := NewAttributionRepository(newTestStore(t))
	ctx := context.Background()
	now := time.Now()
	require.NoError(t, repo.AddPeriod(ctx, sA, now.Add(-24*time.Hour), now.Add(24*time.Hour)))
	require.NoError(t, repo.AddPeriod(ctx, sA, now.Add(-time.Hour), now.Add(48*time.Hour)))
	require.NoError(t, repo.AddPeriod(ctx, sB, now.Add(-48*time.Hour), now.Add(-time.Hour)))
	n, err := repo.ActiveNow(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
}

func TestDetachKeepsTheNumbersButCutsTheLink(t *testing.T) {
	repo := NewAttributionRepository(newTestStore(t))
	ctx := context.Background()
	day := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	_, _, err := repo.RegisterStudent(ctx, sA, "google", day)
	require.NoError(t, err)
	require.NoError(t, repo.AddPeriod(ctx, sA, day, day.AddDate(0, 0, 30)))
	require.NoError(t, repo.AddPeriod(ctx, sA, day.AddDate(0, 0, 10), day.AddDate(0, 0, 40)))

	require.NoError(t, repo.Detach(ctx, sA))
	require.NoError(t, repo.Detach(ctx, sA), "erasing twice is harmless")

	src, err := repo.SourceOf(ctx, sA)
	require.NoError(t, err)
	assert.Equal(t, UnknownSource, src, "the id is gone")
	rows, err := repo.Funnel(ctx, day, day)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.EqualValues(t, 1, rows[0].Registered, "the cohort keeps its size")
	days, err := repo.ActiveSubscriptions(ctx, day.AddDate(0, 0, 12), day.AddDate(0, 0, 12))
	require.NoError(t, err)
	assert.EqualValues(t, 1, days[0].Value, "the two periods still belong to one student")
}
