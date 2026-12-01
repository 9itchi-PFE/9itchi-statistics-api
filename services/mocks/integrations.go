package mocks

import (
	"context"
	"fmt"
	"time"

	"9itchi-statistics-api/models"
	"9itchi-statistics-api/models/api"
	"9itchi-statistics-api/models/db"
	"9itchi-statistics-api/repositories"
)

// IntegrationRepository keeps everything in memory (one month only) and honors the repository contract: keys in
// created order, ErrConflict on a duplicate (provider, fingerprint), ErrNotFound on an unknown id.
type IntegrationRepository struct {
	Settings map[string]db.IntegrationSetting
	Usage    map[string]int64
	Keys     []db.IntegrationKey
	KeyUsage []db.IntegrationKeyUsage
	seq      int
}

func NewIntegrationRepository() *IntegrationRepository {
	return &IntegrationRepository{Settings: map[string]db.IntegrationSetting{}, Usage: map[string]int64{}}
}

func (m *IntegrationRepository) ListSettings(context.Context) ([]db.IntegrationSetting, error) {
	var out []db.IntegrationSetting
	for _, s := range m.Settings {
		out = append(out, s)
	}
	return out, nil
}

func (m *IntegrationRepository) GetSetting(_ context.Context, provider string) (*db.IntegrationSetting, error) {
	s, ok := m.Settings[provider]
	if !ok {
		return nil, repositories.ErrNotFound
	}
	return &s, nil
}

func (m *IntegrationRepository) SaveSetting(_ context.Context, s db.IntegrationSetting) error {
	m.Settings[s.Provider] = s
	return nil
}

func (m *IntegrationRepository) AddUsage(_ context.Context, provider string, _ time.Time, amount int64) error {
	m.Usage[provider] += amount
	return nil
}

func (m *IntegrationRepository) ListUsage(context.Context, time.Time) ([]db.IntegrationUsage, error) {
	var out []db.IntegrationUsage
	for p, u := range m.Usage {
		out = append(out, db.IntegrationUsage{Provider: p, Used: u})
	}
	return out, nil
}

func (m *IntegrationRepository) ListKeys(_ context.Context, provider string) ([]db.IntegrationKey, error) {
	var out []db.IntegrationKey
	for _, k := range m.Keys {
		if provider == "" || k.Provider == provider {
			out = append(out, k)
		}
	}
	return out, nil
}

func (m *IntegrationRepository) find(provider, id string) int {
	for n, k := range m.Keys {
		if k.Provider == provider && k.ID == id {
			return n
		}
	}
	return -1
}

func (m *IntegrationRepository) duplicate(k db.IntegrationKey) bool {
	for _, o := range m.Keys {
		if o.Provider == k.Provider && o.Fingerprint == k.Fingerprint && o.ID != k.ID {
			return true
		}
	}
	return false
}

func (m *IntegrationRepository) GetKey(_ context.Context, provider, id string) (*db.IntegrationKey, error) {
	n := m.find(provider, id)
	if n < 0 {
		return nil, repositories.ErrNotFound
	}
	k := m.Keys[n]
	return &k, nil
}

func (m *IntegrationRepository) CreateKey(_ context.Context, k db.IntegrationKey) (*db.IntegrationKey, error) {
	if m.duplicate(k) {
		return nil, repositories.ErrConflict
	}
	m.seq++
	k.ID = fmt.Sprintf("00000000-0000-4000-8000-%012d", m.seq)
	m.Keys = append(m.Keys, k)
	return &k, nil
}

func (m *IntegrationRepository) UpdateKey(_ context.Context, k db.IntegrationKey) (*db.IntegrationKey, error) {
	n := m.find(k.Provider, k.ID)
	if n < 0 {
		return nil, repositories.ErrNotFound
	}
	if m.duplicate(k) {
		return nil, repositories.ErrConflict
	}
	m.Keys[n] = k
	return &k, nil
}

func (m *IntegrationRepository) DeleteKey(_ context.Context, provider, id string) error {
	n := m.find(provider, id)
	if n < 0 {
		return repositories.ErrNotFound
	}
	m.Keys = append(m.Keys[:n], m.Keys[n+1:]...)
	return nil
}

func (m *IntegrationRepository) AddKeyUsage(_ context.Context, u db.IntegrationKeyUsage) error {
	for n, o := range m.KeyUsage {
		if o.Provider == u.Provider && o.Fingerprint == u.Fingerprint {
			m.KeyUsage[n].Used += u.Used
			if u.Hint != "" {
				m.KeyUsage[n].Hint = u.Hint
			}
			return nil
		}
	}
	m.KeyUsage = append(m.KeyUsage, u)
	return nil
}

func (m *IntegrationRepository) ListKeyUsage(context.Context, time.Time) ([]db.IntegrationKeyUsage, error) {
	return append([]db.IntegrationKeyUsage(nil), m.KeyUsage...), nil
}

type IntegrationService struct {
	ListFunc                func(context.Context) (*api.IntegrationsResponse, *models.ApiError)
	UpdateFunc              func(context.Context, string, api.UpdateIntegrationRequest) (*api.IntegrationResponse, *models.ApiError)
	CreateKeyFunc           func(context.Context, string, api.CreateKeyRequest) (*api.IntegrationKey, *models.ApiError)
	UpdateKeyFunc           func(context.Context, string, string, api.UpdateKeyRequest) (*api.IntegrationKey, *models.ApiError)
	DeleteKeyFunc           func(context.Context, string, string) *models.ApiError
	RecordUsageFunc         func(context.Context, string, int64, string, string) *models.ApiError
	TokenFunc               func(context.Context, string) (*api.TokenResponse, *models.ApiError)
	MigrateLegacyTokensFunc func(context.Context) error
}

func (m *IntegrationService) List(ctx context.Context) (*api.IntegrationsResponse, *models.ApiError) {
	return m.ListFunc(ctx)
}

func (m *IntegrationService) Update(ctx context.Context, provider string, req api.UpdateIntegrationRequest) (*api.IntegrationResponse, *models.ApiError) {
	return m.UpdateFunc(ctx, provider, req)
}

func (m *IntegrationService) CreateKey(ctx context.Context, provider string, req api.CreateKeyRequest) (*api.IntegrationKey, *models.ApiError) {
	return m.CreateKeyFunc(ctx, provider, req)
}

func (m *IntegrationService) UpdateKey(ctx context.Context, provider, id string, req api.UpdateKeyRequest) (*api.IntegrationKey, *models.ApiError) {
	return m.UpdateKeyFunc(ctx, provider, id, req)
}

func (m *IntegrationService) DeleteKey(ctx context.Context, provider, id string) *models.ApiError {
	return m.DeleteKeyFunc(ctx, provider, id)
}

func (m *IntegrationService) RecordUsage(ctx context.Context, provider string, amount int64, key, hint string) *models.ApiError {
	return m.RecordUsageFunc(ctx, provider, amount, key, hint)
}

func (m *IntegrationService) Token(ctx context.Context, provider string) (*api.TokenResponse, *models.ApiError) {
	return m.TokenFunc(ctx, provider)
}

func (m *IntegrationService) MigrateLegacyTokens(ctx context.Context) error {
	return m.MigrateLegacyTokensFunc(ctx)
}
