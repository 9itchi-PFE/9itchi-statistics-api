package api

// IntegrationResponse is one AI provider or plugin with its monthly quota and consumption.
// The token itself is never returned, only whether one is set and its last characters.
type IntegrationResponse struct {
	Provider  string `json:"provider"`
	Label     string `json:"label"`
	Kind      string `json:"kind"`
	Unit      string `json:"unit"`
	Quota     int64  `json:"quota"`
	Used      int64  `json:"used"`
	Remaining int64  `json:"remaining"`
	// Percent is used/quota in percent, 0 without a quota; it can exceed 100.
	Percent int `json:"percent"`
	// HasToken is true when at least one admin key is enabled; TokenHint is the hint of the first one.
	HasToken  bool   `json:"has_token"`
	TokenHint string `json:"token_hint"`
	// Balance is what is left right now on the accounts of the active keys (all their users, not only 9itchi),
	// summed; null when the provider has no balance API, no key is known, or no provider answered.
	Balance *Balance         `json:"balance"`
	Keys    []IntegrationKey `json:"keys"`
}

// IntegrationKey is one API key of a provider, never the key itself. Source "admin" keys are set on the page
// (ID is a uuid); "env" keys come from the server configuration or were only seen in usage reports (ID "env-<fp>").
type IntegrationKey struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Hint    string `json:"hint"`
	Source  string `json:"source"`
	Enabled bool   `json:"enabled"`
	// Used is this month's consumption reported for this key.
	Used int64 `json:"used"`
	// Active keys are the ones services call: enabled admin keys, else the env keys when no admin key is enabled.
	Active  bool     `json:"active"`
	Balance *Balance `json:"balance"`
}

// CreateKeyRequest adds an admin key to a provider.
type CreateKeyRequest struct {
	Label string `json:"label"`
	Token string `json:"token"`
}

// UpdateKeyRequest changes an admin key; Token replaces its value.
type UpdateKeyRequest struct {
	Label   *string `json:"label"`
	Enabled *bool   `json:"enabled"`
	Token   *string `json:"token"`
}

type Balance struct {
	Left     int64  `json:"left"`
	Limit    int64  `json:"limit"`
	ResetsOn string `json:"resets_on"`
}

type IntegrationsResponse struct {
	Month        string                `json:"month"`
	Integrations []IntegrationResponse `json:"integrations"`
}

// UpdateIntegrationRequest sets the monthly quota (0 = none). Token is only read to reject it: keys have their
// own routes now.
type UpdateIntegrationRequest struct {
	Quota *int64  `json:"quota"`
	Token *string `json:"token"`
}

// UsageRequest is what a call consumed. Key is the fingerprint of the key used and Hint its "••••abcd"; both are
// optional (then only the provider total moves).
type UsageRequest struct {
	Amount int64  `json:"amount" binding:"required"`
	Key    string `json:"key"`
	Hint   string `json:"hint"`
}

type TokenResponse struct {
	Token string `json:"token"`
}
