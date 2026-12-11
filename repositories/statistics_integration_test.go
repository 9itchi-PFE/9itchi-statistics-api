//go:build integration

package repositories

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIncrementAtomicallyUpsertsByNameAndDay(t *testing.T) {
	repo := NewStatisticsRepository(newTestStore(t))
	ctx := context.Background()
	day := time.Date(2026, 1, 2, 22, 0, 0, 0, time.FixedZone("offset", 2*60*60))

	const increments = 12
	errs := make(chan error, increments)
	var wg sync.WaitGroup
	for i := 0; i < increments; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := repo.Increment(ctx, "email_sent", day)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	rows, err := repo.List(ctx, day.UTC(), day.UTC())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(increments), rows[0].Value)
}

func TestAddSumsByNameAndDay(t *testing.T) {
	repo := NewStatisticsRepository(newTestStore(t))
	ctx := context.Background()
	day := time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)
	_, err := repo.Add(ctx, "revenue_millimes", day, 35000)
	require.NoError(t, err)
	m, err := repo.Add(ctx, "revenue_millimes", day.Add(time.Hour), 30000)
	require.NoError(t, err)
	require.Equal(t, int64(65000), m.Value)
	m, err = repo.Increment(ctx, "payment_completed", day)
	require.NoError(t, err)
	require.Equal(t, int64(1), m.Value)
	other, err := repo.Add(ctx, "revenue_millimes", day.AddDate(0, 0, 1), 1000)
	require.NoError(t, err)
	require.Equal(t, int64(1000), other.Value, "another day starts from nothing")
}

func TestClaimCountsAnEventOnce(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	repo := NewStatisticsRepository(store)

	first, err := repo.Claim(ctx, "evt-1")
	require.NoError(t, err)
	assert.True(t, first)
	again, err := repo.Claim(ctx, "evt-1")
	require.NoError(t, err)
	assert.False(t, again, "the second delivery")

	// In a transaction that fails, the claim goes with the count: the next delivery counts it.
	err = store.WithTx(ctx, func(ctx context.Context) error {
		if _, err := repo.Claim(ctx, "evt-2"); err != nil {
			return err
		}
		return errors.New("increment failed")
	})
	require.Error(t, err)
	fresh, err := repo.Claim(ctx, "evt-2")
	require.NoError(t, err)
	assert.True(t, fresh)
}

func TestPaymentFailuresCountPerDayStageReason(t *testing.T) {
	repo := NewStatisticsRepository(newTestStore(t))
	ctx := context.Background()
	d1 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	d2 := d1.AddDate(0, 0, 1)
	for _, f := range []struct {
		day                 time.Time
		stage, reason, code string
	}{
		{d1, "checkout_error", "provider_unavailable", ""},
		{d1, "checkout_error", "provider_unavailable", ""},
		{d2, "checkout_error", "provider_unavailable", ""},
		{d2, "return_failed", "declined", "140"},
		{d2, "return_failed", "declined", "140"},
		{d2, "return_failed", "declined", "-2"},
	} {
		require.NoError(t, repo.AddFailure(ctx, f.day, f.stage, f.reason, f.code))
	}

	all, err := repo.Failures(ctx, d1, d2)
	require.NoError(t, err)
	require.Len(t, all, 3, "grouped by stage, reason and code, days summed")
	require.Equal(t, "checkout_error", all[0].Stage)
	require.Equal(t, int64(3), all[0].Count)
	require.Equal(t, "-2", all[1].Code)
	require.Equal(t, int64(1), all[1].Count)
	require.Equal(t, "140", all[2].Code)
	require.Equal(t, int64(2), all[2].Count)

	one, err := repo.Failures(ctx, d2, d2)
	require.NoError(t, err)
	require.Len(t, one, 3)

	none, err := repo.Failures(ctx, d2.AddDate(0, 0, 5), d2.AddDate(0, 0, 6))
	require.NoError(t, err)
	require.Empty(t, none)
}
