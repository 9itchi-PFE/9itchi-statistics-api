-- +goose Up
-- Several API keys per provider: integration_settings keeps the quota, its token columns become legacy (moved here
-- at startup). The fingerprint (first 16 hex of sha256) tells keys apart without storing them in clear.
CREATE TABLE integration_keys (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  provider text NOT NULL,
  label text NOT NULL DEFAULT '' CHECK (length(label) <= 60),
  token_enc text NOT NULL,
  token_hint text NOT NULL,
  fingerprint text NOT NULL,
  enabled boolean NOT NULL DEFAULT true,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (provider, fingerprint)
);

-- What each key consumed in a month, as reported by the services (admin keys and env keys alike).
CREATE TABLE integration_key_usage (
  provider text NOT NULL,
  fingerprint text NOT NULL,
  hint text NOT NULL DEFAULT '',
  month date NOT NULL,
  used bigint NOT NULL DEFAULT 0 CHECK (used >= 0),
  PRIMARY KEY (provider, fingerprint, month)
);

-- +goose Down
DROP TABLE integration_key_usage;
DROP TABLE integration_keys;
