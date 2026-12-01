package db

import "time"

// IntegrationSetting maps table integration_settings. TokenEnc is the AES-GCM sealed API token.
type IntegrationSetting struct {
	Provider  string    `db:"provider"`
	Quota     int64     `db:"quota"`
	TokenEnc  string    `db:"token_enc"`
	TokenHint string    `db:"token_hint"`
	UpdatedAt time.Time `db:"updated_at"`
}

// IntegrationUsage maps table integration_usage: what a provider consumed in a month (first day).
type IntegrationUsage struct {
	Provider string    `db:"provider"`
	Month    time.Time `db:"month"`
	Used     int64     `db:"used"`
}

// IntegrationKey maps table integration_keys: one admin API key of a provider. TokenEnc is the AES-GCM sealed key,
// Fingerprint the first 16 hex chars of its sha256 (how services report which key they used).
type IntegrationKey struct {
	ID          string    `db:"id"`
	Provider    string    `db:"provider"`
	Label       string    `db:"label"`
	TokenEnc    string    `db:"token_enc"`
	TokenHint   string    `db:"token_hint"`
	Fingerprint string    `db:"fingerprint"`
	Enabled     bool      `db:"enabled"`
	CreatedAt   time.Time `db:"created_at"`
	UpdatedAt   time.Time `db:"updated_at"`
}

// IntegrationKeyUsage maps table integration_key_usage: what one key (by fingerprint) consumed in a month.
type IntegrationKeyUsage struct {
	Provider    string    `db:"provider"`
	Fingerprint string    `db:"fingerprint"`
	Hint        string    `db:"hint"`
	Month       time.Time `db:"month"`
	Used        int64     `db:"used"`
}
