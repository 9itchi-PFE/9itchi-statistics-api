//go:build integration

package repositories

import (
	"context"
	"testing"
	"time"

	"9itchi-statistics-api/models/db"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIntegrationKeysCRUD(t *testing.T) {
	repo := NewIntegrationRepository(newTestStore(t))
	ctx := context.Background()

	first, err := repo.CreateKey(ctx, db.IntegrationKey{Provider: "hunter", Label: "Clé 1", TokenEnc: "enc1", TokenHint: "••••0001", Fingerprint: "0000000000000001", Enabled: true})
	require.NoError(t, err)
	assert.Len(t, first.ID, 36)
	second, err := repo.CreateKey(ctx, db.IntegrationKey{Provider: "hunter", TokenEnc: "enc2", TokenHint: "••••0002", Fingerprint: "0000000000000002", Enabled: true})
	require.NoError(t, err)
	_, err = repo.CreateKey(ctx, db.IntegrationKey{Provider: "apollo", TokenEnc: "enc1", TokenHint: "••••0001", Fingerprint: "0000000000000001", Enabled: true})
	require.NoError(t, err, "same fingerprint on another provider")
	_, err = repo.CreateKey(ctx, db.IntegrationKey{Provider: "hunter", TokenEnc: "enc1b", TokenHint: "••••0001", Fingerprint: "0000000000000001"})
	assert.ErrorIs(t, err, ErrConflict)

	keys, err := repo.ListKeys(ctx, "hunter")
	require.NoError(t, err)
	require.Len(t, keys, 2)
	assert.Equal(t, first.ID, keys[0].ID, "created order")
	all, err := repo.ListKeys(ctx, "")
	require.NoError(t, err)
	assert.Len(t, all, 3)

	second.Label, second.Enabled = "Backup", false
	updated, err := repo.UpdateKey(ctx, *second)
	require.NoError(t, err)
	assert.Equal(t, "Backup", updated.Label)
	assert.False(t, updated.Enabled)
	second.Fingerprint = first.Fingerprint
	_, err = repo.UpdateKey(ctx, *second)
	assert.ErrorIs(t, err, ErrConflict)

	got, err := repo.GetKey(ctx, "hunter", first.ID)
	require.NoError(t, err)
	assert.Equal(t, "enc1", got.TokenEnc)
	_, err = repo.GetKey(ctx, "apollo", first.ID)
	assert.ErrorIs(t, err, ErrNotFound)

	require.NoError(t, repo.DeleteKey(ctx, "hunter", first.ID))
	assert.ErrorIs(t, repo.DeleteKey(ctx, "hunter", first.ID), ErrNotFound)
	_, err = repo.UpdateKey(ctx, *first)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestIntegrationKeyUsageUpsertsAndKeepsHint(t *testing.T) {
	repo := NewIntegrationRepository(newTestStore(t))
	ctx := context.Background()
	month := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	require.NoError(t, repo.AddKeyUsage(ctx, db.IntegrationKeyUsage{Provider: "hunter", Fingerprint: "0000000000000001", Hint: "••••0001", Month: month, Used: 3}))
	require.NoError(t, repo.AddKeyUsage(ctx, db.IntegrationKeyUsage{Provider: "hunter", Fingerprint: "0000000000000001", Month: month, Used: 2}))
	require.NoError(t, repo.AddKeyUsage(ctx, db.IntegrationKeyUsage{Provider: "hunter", Fingerprint: "0000000000000002", Month: month.AddDate(0, -1, 0), Used: 9}))

	usage, err := repo.ListKeyUsage(ctx, month)
	require.NoError(t, err)
	require.Len(t, usage, 1)
	assert.Equal(t, int64(5), usage[0].Used)
	assert.Equal(t, "••••0001", usage[0].Hint, "an empty hint keeps the last one")
}
