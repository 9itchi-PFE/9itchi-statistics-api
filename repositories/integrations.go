package repositories

import (
	"context"
	"time"

	"9itchi-statistics-api/models/db"

	"github.com/jackc/pgx/v5"
)

// IntegrationRepository is the only layer that touches PostgreSQL for provider settings and usage.
type IntegrationRepository interface {
	ListSettings(ctx context.Context) ([]db.IntegrationSetting, error)
	// GetSetting returns ErrNotFound when the provider was never configured.
	GetSetting(ctx context.Context, provider string) (*db.IntegrationSetting, error)
	SaveSetting(ctx context.Context, s db.IntegrationSetting) error
	AddUsage(ctx context.Context, provider string, month time.Time, amount int64) error
	ListUsage(ctx context.Context, month time.Time) ([]db.IntegrationUsage, error)
	ListKeys(ctx context.Context, provider string) ([]db.IntegrationKey, error)
	// GetKey, UpdateKey and DeleteKey return ErrNotFound for an unknown id; CreateKey and UpdateKey return
	// ErrConflict when the provider already has a key with that fingerprint.
	GetKey(ctx context.Context, provider, id string) (*db.IntegrationKey, error)
	CreateKey(ctx context.Context, k db.IntegrationKey) (*db.IntegrationKey, error)
	UpdateKey(ctx context.Context, k db.IntegrationKey) (*db.IntegrationKey, error)
	DeleteKey(ctx context.Context, provider, id string) error
	AddKeyUsage(ctx context.Context, u db.IntegrationKeyUsage) error
	ListKeyUsage(ctx context.Context, month time.Time) ([]db.IntegrationKeyUsage, error)
}

type integrationRepository struct {
	store *Store
}

func NewIntegrationRepository(store *Store) IntegrationRepository {
	return &integrationRepository{store: store}
}

func (r *integrationRepository) ListSettings(ctx context.Context) ([]db.IntegrationSetting, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	rows, err := r.store.Conn(ctx).Query(ctx, `
		SELECT provider, quota, token_enc, token_hint, updated_at FROM integration_settings ORDER BY provider`)
	if err != nil {
		return nil, MapError(err)
	}
	settings, err := pgx.CollectRows(rows, pgx.RowToStructByName[db.IntegrationSetting])
	return settings, MapError(err)
}

func (r *integrationRepository) GetSetting(ctx context.Context, provider string) (*db.IntegrationSetting, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	rows, err := r.store.Conn(ctx).Query(ctx, `
		SELECT provider, quota, token_enc, token_hint, updated_at FROM integration_settings WHERE provider = $1`, provider)
	if err != nil {
		return nil, MapError(err)
	}
	setting, err := pgx.CollectOneRow(rows, pgx.RowToAddrOfStructByName[db.IntegrationSetting])
	return setting, MapError(err)
}

func (r *integrationRepository) SaveSetting(ctx context.Context, s db.IntegrationSetting) error {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	_, err := r.store.Conn(ctx).Exec(ctx, `
		INSERT INTO integration_settings (provider, quota, token_enc, token_hint, updated_at)
		VALUES ($1, $2, $3, $4, now())
		ON CONFLICT (provider) DO UPDATE
		SET quota = EXCLUDED.quota, token_enc = EXCLUDED.token_enc, token_hint = EXCLUDED.token_hint, updated_at = now()`,
		s.Provider, s.Quota, s.TokenEnc, s.TokenHint)
	return MapError(err)
}

func (r *integrationRepository) AddUsage(ctx context.Context, provider string, month time.Time, amount int64) error {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	_, err := r.store.Conn(ctx).Exec(ctx, `
		INSERT INTO integration_usage (provider, month, used)
		VALUES ($1, $2::date, $3)
		ON CONFLICT (provider, month) DO UPDATE SET used = integration_usage.used + EXCLUDED.used`,
		provider, month.UTC().Format(time.DateOnly), amount)
	return MapError(err)
}

func (r *integrationRepository) ListUsage(ctx context.Context, month time.Time) ([]db.IntegrationUsage, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	rows, err := r.store.Conn(ctx).Query(ctx, `
		SELECT provider, month, used FROM integration_usage WHERE month = $1::date`, month.UTC().Format(time.DateOnly))
	if err != nil {
		return nil, MapError(err)
	}
	usage, err := pgx.CollectRows(rows, pgx.RowToStructByName[db.IntegrationUsage])
	return usage, MapError(err)
}

const keyColumns = `id::text AS id, provider, label, token_enc, token_hint, fingerprint, enabled, created_at, updated_at`

// ListKeys returns the admin keys of a provider ("" = every provider) in created order.
func (r *integrationRepository) ListKeys(ctx context.Context, provider string) ([]db.IntegrationKey, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	rows, err := r.store.Conn(ctx).Query(ctx, `
		SELECT `+keyColumns+` FROM integration_keys WHERE $1 = '' OR provider = $1 ORDER BY created_at, id`, provider)
	if err != nil {
		return nil, MapError(err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowToStructByName[db.IntegrationKey])
	return keys, MapError(err)
}

func (r *integrationRepository) GetKey(ctx context.Context, provider, id string) (*db.IntegrationKey, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	rows, err := r.store.Conn(ctx).Query(ctx, `
		SELECT `+keyColumns+` FROM integration_keys WHERE provider = $1 AND id = $2::uuid`, provider, id)
	if err != nil {
		return nil, MapError(err)
	}
	key, err := pgx.CollectOneRow(rows, pgx.RowToAddrOfStructByName[db.IntegrationKey])
	return key, MapError(err)
}

func (r *integrationRepository) CreateKey(ctx context.Context, k db.IntegrationKey) (*db.IntegrationKey, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	rows, err := r.store.Conn(ctx).Query(ctx, `
		INSERT INTO integration_keys (provider, label, token_enc, token_hint, fingerprint, enabled)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING `+keyColumns,
		k.Provider, k.Label, k.TokenEnc, k.TokenHint, k.Fingerprint, k.Enabled)
	if err != nil {
		return nil, MapError(err)
	}
	key, err := pgx.CollectOneRow(rows, pgx.RowToAddrOfStructByName[db.IntegrationKey])
	return key, MapError(err)
}

func (r *integrationRepository) UpdateKey(ctx context.Context, k db.IntegrationKey) (*db.IntegrationKey, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	rows, err := r.store.Conn(ctx).Query(ctx, `
		UPDATE integration_keys
		SET label = $3, token_enc = $4, token_hint = $5, fingerprint = $6, enabled = $7, updated_at = now()
		WHERE provider = $1 AND id = $2::uuid
		RETURNING `+keyColumns,
		k.Provider, k.ID, k.Label, k.TokenEnc, k.TokenHint, k.Fingerprint, k.Enabled)
	if err != nil {
		return nil, MapError(err)
	}
	key, err := pgx.CollectOneRow(rows, pgx.RowToAddrOfStructByName[db.IntegrationKey])
	return key, MapError(err)
}

func (r *integrationRepository) DeleteKey(ctx context.Context, provider, id string) error {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	tag, err := r.store.Conn(ctx).Exec(ctx, `DELETE FROM integration_keys WHERE provider = $1 AND id = $2::uuid`, provider, id)
	if err != nil {
		return MapError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AddKeyUsage adds to one key's monthly usage, keeping the latest non-empty hint.
func (r *integrationRepository) AddKeyUsage(ctx context.Context, u db.IntegrationKeyUsage) error {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	_, err := r.store.Conn(ctx).Exec(ctx, `
		INSERT INTO integration_key_usage (provider, fingerprint, hint, month, used)
		VALUES ($1, $2, $3, $4::date, $5)
		ON CONFLICT (provider, fingerprint, month) DO UPDATE
		SET used = integration_key_usage.used + EXCLUDED.used,
		    hint = COALESCE(NULLIF(EXCLUDED.hint, ''), integration_key_usage.hint)`,
		u.Provider, u.Fingerprint, u.Hint, u.Month.UTC().Format(time.DateOnly), u.Used)
	return MapError(err)
}

func (r *integrationRepository) ListKeyUsage(ctx context.Context, month time.Time) ([]db.IntegrationKeyUsage, error) {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	rows, err := r.store.Conn(ctx).Query(ctx, `
		SELECT provider, fingerprint, hint, month, used FROM integration_key_usage
		WHERE month = $1::date ORDER BY provider, fingerprint`, month.UTC().Format(time.DateOnly))
	if err != nil {
		return nil, MapError(err)
	}
	usage, err := pgx.CollectRows(rows, pgx.RowToStructByName[db.IntegrationKeyUsage])
	return usage, MapError(err)
}
