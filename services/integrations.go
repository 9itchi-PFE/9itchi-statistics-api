package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"9itchi-statistics-api/models"
	"9itchi-statistics-api/models/api"
	"9itchi-statistics-api/models/db"
	"9itchi-statistics-api/pkg/balance"
	"9itchi-statistics-api/repositories"
	"9itchi-statistics-api/utils"

	"go.uber.org/zap"
)

const (
	KindAI     = "ai"
	KindPlugin = "plugin"

	maxTokenLength = 512
	maxLabelLength = 60
	// maxHintLength fits "••••" plus 4 characters; a longer reported hint is dropped.
	maxHintLength = 16

	SourceAdmin = "admin"
	SourceEnv   = "env"
	// envKeyPrefix marks the id of a key the admin cannot change ("env-<fingerprint>").
	envKeyPrefix = "env-"
)

var (
	fingerprintPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)
	uuidPattern        = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// Integration describes a paid provider the platform consumes: the catalog is the only place to register a new one.
type Integration struct {
	Provider string
	Label    string
	Kind     string
	Unit     string
}

// Integrations is the catalog of providers whose consumption is tracked, in display order.
var Integrations = []Integration{
	{Provider: "gemini", Label: "Gemini", Kind: KindAI, Unit: "tokens"},
	{Provider: "openai", Label: "OpenAI", Kind: KindAI, Unit: "tokens"},
	{Provider: "llamaindex", Label: "LlamaIndex Extract", Kind: KindPlugin, Unit: "documents"},
	{Provider: "hunter", Label: "Hunter.io", Kind: KindPlugin, Unit: "credits"},
	{Provider: "apollo", Label: "Apollo", Kind: KindPlugin, Unit: "credits"},
	{Provider: "quickenrich", Label: "QuickEnrich", Kind: KindPlugin, Unit: "credits"},
	// Job boards read by job-api: one unit per API call (what each provider bills or rate-limits).
	{Provider: "adzuna", Label: "Adzuna", Kind: KindPlugin, Unit: "calls"},
	{Provider: "jsearch", Label: "JSearch (RapidAPI)", Kind: KindPlugin, Unit: "calls"},
	{Provider: "theirstack", Label: "TheirStack", Kind: KindPlugin, Unit: "calls"},
	{Provider: "careerjet", Label: "Careerjet", Kind: KindPlugin, Unit: "calls"},
}

// IntegrationService tracks the monthly consumption of AI providers and plugins against their quota, and holds
// the API keys an admin can add or replace without a deploy (several per provider).
type IntegrationService interface {
	List(ctx context.Context) (*api.IntegrationsResponse, *models.ApiError)
	Update(ctx context.Context, provider string, req api.UpdateIntegrationRequest) (*api.IntegrationResponse, *models.ApiError)
	CreateKey(ctx context.Context, provider string, req api.CreateKeyRequest) (*api.IntegrationKey, *models.ApiError)
	UpdateKey(ctx context.Context, provider, id string, req api.UpdateKeyRequest) (*api.IntegrationKey, *models.ApiError)
	DeleteKey(ctx context.Context, provider, id string) *models.ApiError
	// RecordUsage adds amount to the provider; key is the fingerprint of the key used ("" = unknown), hint its hint.
	RecordUsage(ctx context.Context, provider string, amount int64, key, hint string) *models.ApiError
	Token(ctx context.Context, provider string) (*api.TokenResponse, *models.ApiError)
	// MigrateLegacyTokens moves the single token of integration_settings to integration_keys (idempotent).
	MigrateLegacyTokens(ctx context.Context) error
}

const (
	balanceTTL = 5 * time.Minute
	// balanceTimeout: Hunter /v2/account regularly takes more than 5 s in prod.
	balanceTimeout = 10 * time.Second
)

type integrationService struct {
	repo   repositories.IntegrationRepository
	config utils.AppConfig
	now    func() time.Time
	// fetchers read a provider's live balance (balance.Fetchers); client is their HTTP client.
	fetchers map[string]balance.Fetcher
	client   *http.Client

	mu sync.Mutex
	// balances is the cache per provider, then per key fingerprint.
	balances map[string]map[string]cachedBalance
}

// cachedBalance keeps a provider answer (or its failure, as nil) for balanceTTL, so the page does not ask the
// provider on every load.
type cachedBalance struct {
	value *api.Balance
	at    time.Time
}

func NewIntegrationService(repo repositories.IntegrationRepository, config utils.AppConfig) IntegrationService {
	return &integrationService{
		repo: repo, config: config, now: time.Now,
		fetchers: balance.Fetchers, client: &http.Client{Timeout: balanceTimeout},
		balances: map[string]map[string]cachedBalance{},
	}
}

func (s *integrationService) month() time.Time {
	n := s.now().UTC()
	return time.Date(n.Year(), n.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func findIntegration(provider string) (Integration, bool) {
	for _, i := range Integrations {
		if i.Provider == provider {
			return i, true
		}
	}
	return Integration{}, false
}

func unknownIntegration() *models.ApiError {
	return &models.ApiError{Code: http.StatusNotFound, Error: errors.New("unknown integration")}
}

// fingerprint tells keys apart without keeping them: first 16 hex chars of sha256 (same in every service).
func fingerprint(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])[:16]
}

// splitKeys reads a comma separated list of keys (spaces and empty entries out, duplicates once).
func splitKeys(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, k := range strings.Split(s, ",") {
		if k = strings.TrimSpace(k); k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func (s *integrationService) List(ctx context.Context) (*api.IntegrationsResponse, *models.ApiError) {
	month := s.month()
	settings, err := s.repo.ListSettings(ctx)
	if err != nil {
		return nil, internalError("list integration settings", err)
	}
	usage, err := s.repo.ListUsage(ctx, month)
	if err != nil {
		return nil, internalError("list integration usage", err)
	}
	keys, err := s.repo.ListKeys(ctx, "")
	if err != nil {
		return nil, internalError("list integration keys", err)
	}
	keyUsage, err := s.repo.ListKeyUsage(ctx, month)
	if err != nil {
		return nil, internalError("list integration key usage", err)
	}
	settingOf := make(map[string]db.IntegrationSetting, len(settings))
	for _, st := range settings {
		settingOf[st.Provider] = st
	}
	usedOf := make(map[string]int64, len(usage))
	for _, u := range usage {
		usedOf[u.Provider] = u.Used
	}
	keysOf := map[string][]db.IntegrationKey{}
	for _, k := range keys {
		keysOf[k.Provider] = append(keysOf[k.Provider], k)
	}
	keyUsageOf := map[string][]db.IntegrationKeyUsage{}
	for _, u := range keyUsage {
		keyUsageOf[u.Provider] = append(keyUsageOf[u.Provider], u)
	}
	out := &api.IntegrationsResponse{Month: month.Format("2006-01"), Integrations: make([]api.IntegrationResponse, 0, len(Integrations))}
	// plains[n][m] is the clear value of out.Integrations[n].Keys[m] when its balance can be read, else "".
	plains := make([][]string, 0, len(Integrations))
	for _, i := range Integrations {
		r := toIntegrationResponse(i, settingOf[i.Provider], usedOf[i.Provider])
		_, withBalance := s.fetchers[i.Provider]
		var plain []string
		r.Keys, plain = s.providerKeys(i.Provider, keysOf[i.Provider], keyUsageOf[i.Provider], withBalance)
		for _, k := range r.Keys {
			if k.Source == SourceAdmin && k.Enabled {
				r.HasToken, r.TokenHint = true, k.Hint
				break
			}
		}
		out.Integrations = append(out.Integrations, r)
		plains = append(plains, plain)
	}
	var wg sync.WaitGroup
	for n := range out.Integrations {
		r := &out.Integrations[n]
		for m := range r.Keys {
			if plains[n][m] == "" {
				continue
			}
			k, plain := &r.Keys[m], plains[n][m]
			wg.Add(1)
			go func() {
				defer wg.Done()
				k.Balance = s.balance(ctx, r.Provider, plain, k.Hint)
			}()
		}
	}
	wg.Wait()
	for n := range out.Integrations {
		out.Integrations[n].Balance = sumBalances(out.Integrations[n].Keys)
	}
	return out, nil
}

// providerKeys lists a provider's keys: admin keys (created order), then the env keys of the configuration, then
// the fingerprints reported this month that match no known key, each fingerprint once. The second result holds the
// clear value of each key whose balance can be read (withBalance and the value is known), else "".
func (s *integrationService) providerKeys(provider string, admin []db.IntegrationKey, usage []db.IntegrationKeyUsage, withBalance bool) ([]api.IntegrationKey, []string) {
	usedOf := make(map[string]int64, len(usage))
	for _, u := range usage {
		usedOf[u.Fingerprint] = u.Used
	}
	hasEnabled := false
	for _, k := range admin {
		hasEnabled = hasEnabled || k.Enabled
	}
	out := []api.IntegrationKey{}
	var plains []string
	seen := map[string]bool{}
	for _, k := range admin {
		seen[k.Fingerprint] = true
		plain := ""
		if withBalance {
			token, err := utils.Open(s.config, k.TokenEnc)
			if err != nil {
				utils.Logger.Error("open integration key failed", zap.String("provider", provider), zap.Error(err))
			}
			plain = token
		}
		out = append(out, api.IntegrationKey{
			ID: k.ID, Label: k.Label, Hint: k.TokenHint, Source: SourceAdmin,
			Enabled: k.Enabled, Used: usedOf[k.Fingerprint], Active: k.Enabled,
		})
		plains = append(plains, plain)
	}
	// Env keys only serve while no admin key is enabled (services read the admin keys first).
	addEnv := func(fp, hint, plain string) {
		if seen[fp] {
			return
		}
		seen[fp] = true
		out = append(out, api.IntegrationKey{
			ID: envKeyPrefix + fp, Hint: hint, Source: SourceEnv, Enabled: true, Used: usedOf[fp], Active: !hasEnabled,
		})
		plains = append(plains, plain)
	}
	for _, key := range splitKeys(s.config.ProviderKeys[provider]) {
		plain := ""
		if withBalance {
			plain = key
		}
		addEnv(fingerprint(key), tokenHint(key), plain)
	}
	for _, u := range usage {
		addEnv(u.Fingerprint, u.Hint, "")
	}
	return out, plains
}

// sumBalances adds up the balances of the active keys (resets_on = the earliest); nil when none answered.
func sumBalances(keys []api.IntegrationKey) *api.Balance {
	var sum *api.Balance
	for _, k := range keys {
		if !k.Active || k.Balance == nil {
			continue
		}
		if sum == nil {
			sum = &api.Balance{ResetsOn: k.Balance.ResetsOn}
		} else if k.Balance.ResetsOn != "" && (sum.ResetsOn == "" || k.Balance.ResetsOn < sum.ResetsOn) {
			sum.ResetsOn = k.Balance.ResetsOn
		}
		sum.Left += k.Balance.Left
		sum.Limit += k.Balance.Limit
	}
	return sum
}

// balance is the live balance of one key, cached per fingerprint; nil when the provider fails (logged with the
// provider name, the key hint and the error only).
func (s *integrationService) balance(ctx context.Context, provider, key, hint string) *api.Balance {
	fp := fingerprint(key)
	s.mu.Lock()
	c, ok := s.balances[provider][fp]
	s.mu.Unlock()
	if ok && s.now().Sub(c.at) < balanceTTL {
		return c.value
	}
	ctx, cancel := context.WithTimeout(ctx, balanceTimeout)
	defer cancel()
	var value *api.Balance
	b, err := s.fetchers[provider](ctx, s.client, key)
	if err != nil {
		utils.Logger.Warn("integration balance failed", zap.String("provider", provider), zap.String("key", hint), zap.Error(err))
	} else {
		value = &api.Balance{Left: b.Left, Limit: b.Limit, ResetsOn: b.ResetsOn}
	}
	s.mu.Lock()
	if s.balances[provider] == nil {
		s.balances[provider] = map[string]cachedBalance{}
	}
	s.balances[provider][fp] = cachedBalance{value: value, at: s.now()}
	s.mu.Unlock()
	return value
}

// dropBalances forgets a provider's cached balances after one of its keys changed.
func (s *integrationService) dropBalances(provider string) {
	s.mu.Lock()
	delete(s.balances, provider)
	s.mu.Unlock()
}

func toIntegrationResponse(i Integration, st db.IntegrationSetting, used int64) api.IntegrationResponse {
	r := api.IntegrationResponse{
		Provider: i.Provider, Label: i.Label, Kind: i.Kind, Unit: i.Unit,
		Quota: st.Quota, Used: used, Keys: []api.IntegrationKey{},
	}
	if st.Quota > 0 {
		r.Percent = int(used * 100 / st.Quota)
		r.Remaining = max(st.Quota-used, 0)
	}
	return r
}

func (s *integrationService) Update(ctx context.Context, provider string, req api.UpdateIntegrationRequest) (*api.IntegrationResponse, *models.ApiError) {
	if _, ok := findIntegration(provider); !ok {
		return nil, unknownIntegration()
	}
	if req.Token != nil {
		return nil, badRequest("use the keys routes")
	}
	if req.Quota == nil {
		return nil, badRequest("nothing to update")
	}
	if *req.Quota < 0 {
		return nil, badRequest("quota must be 0 or more")
	}
	current, err := s.repo.GetSetting(ctx, provider)
	if err != nil && !errors.Is(err, repositories.ErrNotFound) {
		return nil, internalError("get integration setting", err)
	}
	setting := db.IntegrationSetting{Provider: provider}
	if current != nil {
		setting = *current
	}
	setting.Quota = *req.Quota
	if err := s.repo.SaveSetting(ctx, setting); err != nil {
		return nil, internalError("save integration setting", err)
	}
	list, apiErr := s.List(ctx)
	if apiErr != nil {
		return nil, apiErr
	}
	for _, r := range list.Integrations {
		if r.Provider == provider {
			return &r, nil
		}
	}
	return nil, unknownIntegration()
}

// keyToken checks a key value: one value of at most 512 characters, no spaces, no commas (commas join keys).
func keyToken(raw string) (string, *models.ApiError) {
	token := strings.TrimSpace(raw)
	if token == "" {
		return "", badRequest("token is required")
	}
	if len(token) > maxTokenLength || strings.ContainsAny(token, " \t\r\n,") {
		return "", badRequest("token must be a single value of at most 512 characters, without commas")
	}
	return token, nil
}

func keyLabel(raw string) (string, *models.ApiError) {
	label := strings.TrimSpace(raw)
	if utf8.RuneCountInString(label) > maxLabelLength {
		return "", badRequest("label must be at most 60 characters")
	}
	return label, nil
}

// checkKeyID refuses env keys (set in the server configuration) and ids that cannot be an admin key.
func checkKeyID(id string) *models.ApiError {
	if strings.HasPrefix(id, envKeyPrefix) {
		return badRequest("env keys are set in the server configuration")
	}
	if !uuidPattern.MatchString(id) {
		return keyNotFound()
	}
	return nil
}

func keyNotFound() *models.ApiError {
	return &models.ApiError{Code: http.StatusNotFound, Error: errors.New("key not found")}
}

func keyConflict() *models.ApiError {
	return &models.ApiError{Code: http.StatusConflict, Error: errors.New("this key is already set for this provider")}
}

// sealKey fills the sealed value, hint and fingerprint of k from its clear value.
func (s *integrationService) sealKey(k *db.IntegrationKey, token string) *models.ApiError {
	sealed, err := utils.Seal(s.config, token)
	if err != nil {
		return internalError("seal integration key", err)
	}
	k.TokenEnc, k.TokenHint, k.Fingerprint = sealed, tokenHint(token), fingerprint(token)
	return nil
}

func (s *integrationService) CreateKey(ctx context.Context, provider string, req api.CreateKeyRequest) (*api.IntegrationKey, *models.ApiError) {
	if _, ok := findIntegration(provider); !ok {
		return nil, unknownIntegration()
	}
	label, apiErr := keyLabel(req.Label)
	if apiErr != nil {
		return nil, apiErr
	}
	token, apiErr := keyToken(req.Token)
	if apiErr != nil {
		return nil, apiErr
	}
	k := db.IntegrationKey{Provider: provider, Label: label, Enabled: true}
	if apiErr := s.sealKey(&k, token); apiErr != nil {
		return nil, apiErr
	}
	created, err := s.repo.CreateKey(ctx, k)
	if errors.Is(err, repositories.ErrConflict) {
		return nil, keyConflict()
	}
	if err != nil {
		return nil, internalError("create integration key", err)
	}
	s.dropBalances(provider)
	return s.keyResponse(ctx, *created)
}

func (s *integrationService) UpdateKey(ctx context.Context, provider, id string, req api.UpdateKeyRequest) (*api.IntegrationKey, *models.ApiError) {
	if _, ok := findIntegration(provider); !ok {
		return nil, unknownIntegration()
	}
	if apiErr := checkKeyID(id); apiErr != nil {
		return nil, apiErr
	}
	if req.Label == nil && req.Enabled == nil && req.Token == nil {
		return nil, badRequest("nothing to update")
	}
	k, err := s.repo.GetKey(ctx, provider, id)
	if errors.Is(err, repositories.ErrNotFound) {
		return nil, keyNotFound()
	}
	if err != nil {
		return nil, internalError("get integration key", err)
	}
	if req.Label != nil {
		label, apiErr := keyLabel(*req.Label)
		if apiErr != nil {
			return nil, apiErr
		}
		k.Label = label
	}
	if req.Enabled != nil {
		k.Enabled = *req.Enabled
	}
	if req.Token != nil {
		token, apiErr := keyToken(*req.Token)
		if apiErr != nil {
			return nil, apiErr
		}
		if apiErr := s.sealKey(k, token); apiErr != nil {
			return nil, apiErr
		}
	}
	updated, err := s.repo.UpdateKey(ctx, *k)
	switch {
	case errors.Is(err, repositories.ErrConflict):
		return nil, keyConflict()
	case errors.Is(err, repositories.ErrNotFound):
		return nil, keyNotFound()
	case err != nil:
		return nil, internalError("update integration key", err)
	}
	s.dropBalances(provider)
	return s.keyResponse(ctx, *updated)
}

func (s *integrationService) DeleteKey(ctx context.Context, provider, id string) *models.ApiError {
	if _, ok := findIntegration(provider); !ok {
		return unknownIntegration()
	}
	if apiErr := checkKeyID(id); apiErr != nil {
		return apiErr
	}
	err := s.repo.DeleteKey(ctx, provider, id)
	if errors.Is(err, repositories.ErrNotFound) {
		return keyNotFound()
	}
	if err != nil {
		return internalError("delete integration key", err)
	}
	s.dropBalances(provider)
	return nil
}

// keyResponse is an admin key with this month's usage; its balance shows on the next list.
func (s *integrationService) keyResponse(ctx context.Context, k db.IntegrationKey) (*api.IntegrationKey, *models.ApiError) {
	usage, err := s.repo.ListKeyUsage(ctx, s.month())
	if err != nil {
		return nil, internalError("list integration key usage", err)
	}
	r := api.IntegrationKey{
		ID: k.ID, Label: k.Label, Hint: k.TokenHint, Source: SourceAdmin, Enabled: k.Enabled, Active: k.Enabled,
	}
	for _, u := range usage {
		if u.Provider == k.Provider && u.Fingerprint == k.Fingerprint {
			r.Used = u.Used
		}
	}
	return &r, nil
}

// tokenHint shows the last 4 characters of a long token: enough to tell two tokens apart, useless to an attacker.
func tokenHint(token string) string {
	if len(token) < 12 {
		return "••••"
	}
	return "••••" + token[len(token)-4:]
}

func (s *integrationService) RecordUsage(ctx context.Context, provider string, amount int64, key, hint string) *models.ApiError {
	if _, ok := findIntegration(provider); !ok {
		return unknownIntegration()
	}
	if amount <= 0 {
		return badRequest("amount must be above 0")
	}
	month := s.month()
	if err := s.repo.AddUsage(ctx, provider, month, amount); err != nil {
		return internalError("add integration usage", err)
	}
	// Without a valid fingerprint (older callers) only the provider total moves.
	if !fingerprintPattern.MatchString(key) {
		return nil
	}
	if len(hint) > maxHintLength {
		hint = ""
	}
	u := db.IntegrationKeyUsage{Provider: provider, Fingerprint: key, Hint: hint, Month: month, Used: amount}
	if err := s.repo.AddKeyUsage(ctx, u); err != nil {
		return internalError("add integration key usage", err)
	}
	return nil
}

// Token gives the enabled admin keys joined by "," (created order); 404 when there is none, so callers use their
// env keys.
func (s *integrationService) Token(ctx context.Context, provider string) (*api.TokenResponse, *models.ApiError) {
	if _, ok := findIntegration(provider); !ok {
		return nil, unknownIntegration()
	}
	keys, err := s.repo.ListKeys(ctx, provider)
	if err != nil {
		return nil, internalError("list integration keys", err)
	}
	var tokens []string
	for _, k := range keys {
		if !k.Enabled {
			continue
		}
		// One unreadable row must not take the other keys down with it: skip it, the admin can re-add it.
		token, err := utils.Open(s.config, k.TokenEnc)
		if err != nil {
			utils.Logger.Error("open integration key failed", zap.String("provider", provider), zap.String("hint", k.TokenHint), zap.Error(err))
			continue
		}
		tokens = append(tokens, token)
	}
	if len(tokens) == 0 {
		return nil, &models.ApiError{Code: http.StatusNotFound, Error: errors.New("no token set")}
	}
	return &api.TokenResponse{Token: strings.Join(tokens, ",")}, nil
}

func (s *integrationService) MigrateLegacyTokens(ctx context.Context) error {
	settings, err := s.repo.ListSettings(ctx)
	if err != nil {
		return fmt.Errorf("list integration settings: %w", err)
	}
	providers, moved := 0, 0
	for _, st := range settings {
		if st.TokenEnc == "" {
			continue
		}
		token, err := utils.Open(s.config, st.TokenEnc)
		if err != nil {
			utils.Logger.Error("open legacy integration token failed", zap.String("provider", st.Provider), zap.Error(err))
			continue
		}
		for n, key := range splitKeys(token) {
			k := db.IntegrationKey{Provider: st.Provider, Label: fmt.Sprintf("Clé %d", n+1), Enabled: true}
			if apiErr := s.sealKey(&k, key); apiErr != nil {
				return apiErr.Error
			}
			// A conflict is a key moved by an earlier run that stopped before clearing the setting.
			if _, err := s.repo.CreateKey(ctx, k); err != nil && !errors.Is(err, repositories.ErrConflict) {
				return fmt.Errorf("create integration key: %w", err)
			} else if err == nil {
				moved++
			}
		}
		st.TokenEnc, st.TokenHint = "", ""
		if err := s.repo.SaveSetting(ctx, st); err != nil {
			return fmt.Errorf("clear legacy integration token: %w", err)
		}
		providers++
	}
	if providers > 0 {
		utils.Logger.Info("legacy integration tokens moved to keys", zap.Int("providers", providers), zap.Int("keys", moved))
	}
	return nil
}
