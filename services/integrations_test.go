package services

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"9itchi-statistics-api/models/api"
	"9itchi-statistics-api/models/db"
	"9itchi-statistics-api/pkg/balance"
	"9itchi-statistics-api/services/mocks"
	"9itchi-statistics-api/utils"

	"github.com/stretchr/testify/require"
)

const testEncryptionKey = "0123456789abcdef0123456789abcdef"

func newIntegrationTestService(repo *mocks.IntegrationRepository) IntegrationService {
	svc := NewIntegrationService(repo, utils.AppConfig{EncryptionKey: testEncryptionKey}).(*integrationService)
	svc.now = func() time.Time { return time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC) }
	return svc
}

func ptr[T any](v T) *T { return &v }

func byProvider(list *api.IntegrationsResponse) map[string]api.IntegrationResponse {
	out := map[string]api.IntegrationResponse{}
	for _, i := range list.Integrations {
		out[i.Provider] = i
	}
	return out
}

func TestIntegrationsListComputesUsageAgainstQuota(t *testing.T) {
	repo := mocks.NewIntegrationRepository()
	svc := newIntegrationTestService(repo)
	ctx := context.Background()

	_, apiErr := svc.Update(ctx, "gemini", api.UpdateIntegrationRequest{Quota: ptr(int64(1000))})
	require.Nil(t, apiErr)
	require.Nil(t, svc.RecordUsage(ctx, "gemini", 250, "", ""))
	require.Nil(t, svc.RecordUsage(ctx, "gemini", 100, "", ""))
	require.Nil(t, svc.RecordUsage(ctx, "llamaindex", 5, "", ""))

	list, apiErr := svc.List(ctx)
	require.Nil(t, apiErr)
	require.Equal(t, "2026-11", list.Month)
	require.Len(t, list.Integrations, len(Integrations))
	gemini := list.Integrations[0]
	require.Equal(t, int64(350), gemini.Used)
	require.Equal(t, 35, gemini.Percent)
	require.Equal(t, int64(650), gemini.Remaining)
	require.NotNil(t, gemini.Keys, "keys is [] in JSON, never null")
	require.Empty(t, gemini.Keys)
	llama := byProvider(list)["llamaindex"]
	require.Equal(t, int64(5), llama.Used)
	require.Zero(t, llama.Percent, "no quota set")

	// ai-api reports Groq in tokens like the other AI providers.
	require.Nil(t, svc.RecordUsage(ctx, "groq", 4200, "", ""))
	// Email-api reports the contact finders in credits.
	require.Nil(t, svc.RecordUsage(ctx, "hunter", 1, "", ""))
	require.Nil(t, svc.RecordUsage(ctx, "apollo", 2, "", ""))
	list, apiErr = svc.List(ctx)
	require.Nil(t, apiErr)
	got := byProvider(list)
	require.Equal(t, "tokens", got["groq"].Unit)
	require.Equal(t, int64(4200), got["groq"].Used)
	require.Equal(t, "credits", got["hunter"].Unit)
	require.Equal(t, int64(1), got["hunter"].Used)
	require.Equal(t, int64(2), got["apollo"].Used)
}

func TestSplitKeysAndFingerprint(t *testing.T) {
	require.Equal(t, []string{"k1", "k2"}, splitKeys(" k1, ,k2,k1 "))
	require.Nil(t, splitKeys(""))
	fp := fingerprint("sk-secret-token-1234")
	require.Regexp(t, `^[0-9a-f]{16}$`, fp)
	require.Equal(t, fp, fingerprint("sk-secret-token-1234"))
	require.NotEqual(t, fp, fingerprint("sk-secret-token-1235"))
}

func TestIntegrationKeysAreSealedAndJoinedForServices(t *testing.T) {
	repo := mocks.NewIntegrationRepository()
	svc := newIntegrationTestService(repo)
	ctx := context.Background()

	_, apiErr := svc.Token(ctx, "openai")
	require.Equal(t, http.StatusNotFound, apiErr.Code)

	first, apiErr := svc.CreateKey(ctx, "openai", api.CreateKeyRequest{Label: " Main ", Token: "  sk-secret-token-1234 "})
	require.Nil(t, apiErr)
	require.Equal(t, api.IntegrationKey{ID: first.ID, Label: "Main", Hint: "••••1234", Source: SourceAdmin, Enabled: true, Active: true}, *first)
	require.NotContains(t, repo.Keys[0].TokenEnc, "sk-secret")
	require.Equal(t, fingerprint("sk-secret-token-1234"), repo.Keys[0].Fingerprint)
	second, apiErr := svc.CreateKey(ctx, "openai", api.CreateKeyRequest{Token: "sk-other-token-5678"})
	require.Nil(t, apiErr)

	got, apiErr := svc.Token(ctx, "openai")
	require.Nil(t, apiErr)
	require.Equal(t, "sk-secret-token-1234,sk-other-token-5678", got.Token)

	// A disabled key is not given to the services; with none enabled the route answers 404 (env keys then).
	k, apiErr := svc.UpdateKey(ctx, "openai", first.ID, api.UpdateKeyRequest{Enabled: ptr(false)})
	require.Nil(t, apiErr)
	require.False(t, k.Enabled)
	require.False(t, k.Active)
	got, apiErr = svc.Token(ctx, "openai")
	require.Nil(t, apiErr)
	require.Equal(t, "sk-other-token-5678", got.Token)

	// Replacing the value changes hint and fingerprint; the label stays.
	k, apiErr = svc.UpdateKey(ctx, "openai", second.ID, api.UpdateKeyRequest{Token: ptr("sk-new-token-9999")})
	require.Nil(t, apiErr)
	require.Equal(t, "••••9999", k.Hint)
	require.Equal(t, fingerprint("sk-new-token-9999"), repo.Keys[1].Fingerprint)

	list, apiErr := svc.List(ctx)
	require.Nil(t, apiErr)
	openai := byProvider(list)["openai"]
	require.True(t, openai.HasToken)
	require.Equal(t, "••••9999", openai.TokenHint, "hint of the first enabled admin key")
	require.Len(t, openai.Keys, 2)

	require.Nil(t, svc.DeleteKey(ctx, "openai", second.ID))
	_, apiErr = svc.Token(ctx, "openai")
	require.Equal(t, http.StatusNotFound, apiErr.Code)
	list, apiErr = svc.List(ctx)
	require.Nil(t, apiErr)
	require.False(t, byProvider(list)["openai"].HasToken)
}

func TestIntegrationRejectsBadInput(t *testing.T) {
	repo := mocks.NewIntegrationRepository()
	svc := newIntegrationTestService(repo)
	ctx := context.Background()

	_, apiErr := svc.Update(ctx, "nope", api.UpdateIntegrationRequest{Quota: ptr(int64(1))})
	require.Equal(t, http.StatusNotFound, apiErr.Code)
	_, apiErr = svc.Update(ctx, "gemini", api.UpdateIntegrationRequest{})
	require.Equal(t, http.StatusBadRequest, apiErr.Code)
	_, apiErr = svc.Update(ctx, "gemini", api.UpdateIntegrationRequest{Quota: ptr(int64(-1))})
	require.Equal(t, http.StatusBadRequest, apiErr.Code)
	_, apiErr = svc.Update(ctx, "gemini", api.UpdateIntegrationRequest{Quota: ptr(int64(1)), Token: ptr("sk-token")})
	require.Equal(t, http.StatusBadRequest, apiErr.Code)
	require.Equal(t, "use the keys routes", apiErr.Error.Error())
	require.Equal(t, http.StatusNotFound, svc.RecordUsage(ctx, "nope", 1, "", "").Code)
	require.Equal(t, http.StatusBadRequest, svc.RecordUsage(ctx, "gemini", 0, "", "").Code)

	_, apiErr = svc.CreateKey(ctx, "nope", api.CreateKeyRequest{Token: "sk-token"})
	require.Equal(t, http.StatusNotFound, apiErr.Code)
	for _, token := range []string{"", "  ", "two words", "k1,k2", strings.Repeat("x", 513)} {
		_, apiErr = svc.CreateKey(ctx, "gemini", api.CreateKeyRequest{Token: token})
		require.Equal(t, http.StatusBadRequest, apiErr.Code, token)
	}
	_, apiErr = svc.CreateKey(ctx, "gemini", api.CreateKeyRequest{Label: strings.Repeat("é", 61), Token: "sk-token"})
	require.Equal(t, http.StatusBadRequest, apiErr.Code)

	k, apiErr := svc.CreateKey(ctx, "gemini", api.CreateKeyRequest{Label: strings.Repeat("é", 60), Token: "sk-token-one"})
	require.Nil(t, apiErr)
	_, apiErr = svc.CreateKey(ctx, "gemini", api.CreateKeyRequest{Token: " sk-token-one "})
	require.Equal(t, http.StatusConflict, apiErr.Code)
	// The same value on another provider is another key.
	_, apiErr = svc.CreateKey(ctx, "openai", api.CreateKeyRequest{Token: "sk-token-one"})
	require.Nil(t, apiErr)
	other, apiErr := svc.CreateKey(ctx, "gemini", api.CreateKeyRequest{Token: "sk-token-two"})
	require.Nil(t, apiErr)
	_, apiErr = svc.UpdateKey(ctx, "gemini", other.ID, api.UpdateKeyRequest{Token: ptr("sk-token-one")})
	require.Equal(t, http.StatusConflict, apiErr.Code)

	envID := "env-" + fingerprint("env-key")
	_, apiErr = svc.UpdateKey(ctx, "gemini", envID, api.UpdateKeyRequest{Enabled: ptr(false)})
	require.Equal(t, http.StatusBadRequest, apiErr.Code)
	require.Equal(t, "env keys are set in the server configuration", apiErr.Error.Error())
	apiErr = svc.DeleteKey(ctx, "gemini", envID)
	require.Equal(t, http.StatusBadRequest, apiErr.Code)

	_, apiErr = svc.UpdateKey(ctx, "gemini", k.ID, api.UpdateKeyRequest{})
	require.Equal(t, http.StatusBadRequest, apiErr.Code)
	_, apiErr = svc.UpdateKey(ctx, "gemini", "not-a-uuid", api.UpdateKeyRequest{Enabled: ptr(false)})
	require.Equal(t, http.StatusNotFound, apiErr.Code)
	_, apiErr = svc.UpdateKey(ctx, "openai", k.ID, api.UpdateKeyRequest{Enabled: ptr(false)})
	require.Equal(t, http.StatusNotFound, apiErr.Code, "a key belongs to its provider")
	require.Equal(t, http.StatusNotFound, svc.DeleteKey(ctx, "gemini", "00000000-0000-4000-8000-999999999999").Code)
}

func TestRecordUsageAddsPerKey(t *testing.T) {
	repo := mocks.NewIntegrationRepository()
	svc := newIntegrationTestService(repo)
	ctx := context.Background()

	admin, apiErr := svc.CreateKey(ctx, "hunter", api.CreateKeyRequest{Token: "admin-hunter-key"})
	require.Nil(t, apiErr)
	adminFP := fingerprint("admin-hunter-key")
	envFP := fingerprint("env-hunter-key-2")

	require.Nil(t, svc.RecordUsage(ctx, "hunter", 3, adminFP, "••••-key"))
	require.Nil(t, svc.RecordUsage(ctx, "hunter", 2, adminFP, ""))
	require.Nil(t, svc.RecordUsage(ctx, "hunter", 4, envFP, "••••ey-2"))
	// Not a fingerprint (or an older caller): only the provider total moves.
	require.Nil(t, svc.RecordUsage(ctx, "hunter", 7, "env-hunter-key-2", ""))
	require.Nil(t, svc.RecordUsage(ctx, "hunter", 1, "", ""))
	// An oversized hint is dropped, the usage is kept.
	require.Nil(t, svc.RecordUsage(ctx, "hunter", 1, envFP, strings.Repeat("x", 40)))

	require.Equal(t, int64(18), repo.Usage["hunter"])
	require.Len(t, repo.KeyUsage, 2)
	require.Equal(t, db.IntegrationKeyUsage{Provider: "hunter", Fingerprint: adminFP, Hint: "••••-key", Month: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), Used: 5}, repo.KeyUsage[0])

	list, apiErr := svc.List(ctx)
	require.Nil(t, apiErr)
	hunter := byProvider(list)["hunter"]
	require.Equal(t, int64(18), hunter.Used)
	require.Equal(t, []api.IntegrationKey{
		{ID: admin.ID, Hint: "••••-key", Source: SourceAdmin, Enabled: true, Used: 5, Active: true},
		// Seen only in reports: an env key of a service, pooled with the admin keys.
		{ID: "env-" + envFP, Hint: "••••ey-2", Source: SourceEnv, Enabled: true, Used: 5, Active: true},
	}, hunter.Keys)
}

func TestMigrateLegacyTokensMovesEachKey(t *testing.T) {
	repo := mocks.NewIntegrationRepository()
	config := utils.AppConfig{EncryptionKey: testEncryptionKey}
	sealed, err := utils.Seal(config, "apollo-key-one-1111, apollo-key-two-2222")
	require.NoError(t, err)
	repo.Settings["apollo"] = db.IntegrationSetting{Provider: "apollo", Quota: 50, TokenEnc: sealed, TokenHint: "••••2222"}
	repo.Settings["gemini"] = db.IntegrationSetting{Provider: "gemini", Quota: 10}
	svc := newIntegrationTestService(repo)
	ctx := context.Background()

	require.NoError(t, svc.MigrateLegacyTokens(ctx))
	require.Len(t, repo.Keys, 2)
	require.Equal(t, "Clé 1", repo.Keys[0].Label)
	require.Equal(t, "••••1111", repo.Keys[0].TokenHint)
	require.Equal(t, "Clé 2", repo.Keys[1].Label)
	require.True(t, repo.Keys[1].Enabled)
	require.Equal(t, db.IntegrationSetting{Provider: "apollo", Quota: 50}, repo.Settings["apollo"], "token cleared, quota kept")

	got, apiErr := svc.Token(ctx, "apollo")
	require.Nil(t, apiErr)
	require.Equal(t, "apollo-key-one-1111,apollo-key-two-2222", got.Token)

	// Idempotent, also after a run that stopped before clearing the setting.
	require.NoError(t, svc.MigrateLegacyTokens(ctx))
	repo.Settings["apollo"] = db.IntegrationSetting{Provider: "apollo", Quota: 50, TokenEnc: sealed}
	require.NoError(t, svc.MigrateLegacyTokens(ctx))
	require.Len(t, repo.Keys, 2)
	require.Empty(t, repo.Settings["apollo"].TokenEnc)
}

func TestIntegrationsListAddsLiveBalancePerKey(t *testing.T) {
	repo := mocks.NewIntegrationRepository()
	svc := NewIntegrationService(repo, utils.AppConfig{
		EncryptionKey: testEncryptionKey,
		ProviderKeys:  map[string]string{"hunter": "env-hunter-key-1, env-hunter-key-2", "apollo": ""},
	}).(*integrationService)
	clock := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return clock }
	var mu sync.Mutex
	var keys []string
	answers := map[string]*balance.Balance{
		"env-hunter-key-1":   {Left: 40, Limit: 50, ResetsOn: "2026-12-05"},
		"env-hunter-key-2":   {Left: 10, Limit: 50, ResetsOn: "2026-12-02"},
		"admin-hunter-key-3": {Left: 90, Limit: 100, ResetsOn: ""},
	}
	svc.fetchers = map[string]balance.Fetcher{
		"hunter": func(_ context.Context, _ *http.Client, key string) (*balance.Balance, error) {
			mu.Lock()
			defer mu.Unlock()
			keys = append(keys, key)
			return answers[key], nil
		},
		"apollo": func(context.Context, *http.Client, string) (*balance.Balance, error) {
			t.Fatal("apollo has no key: never asked")
			return nil, nil
		},
	}
	asked := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := append([]string(nil), keys...)
		sort.Strings(out)
		return out
	}
	ctx := context.Background()

	list, apiErr := svc.List(ctx)
	require.Nil(t, apiErr)
	hunter := byProvider(list)["hunter"]
	require.Len(t, hunter.Keys, 2)
	require.Equal(t, api.IntegrationKey{
		ID: "env-" + fingerprint("env-hunter-key-1"), Hint: "••••ey-1", Source: SourceEnv, Enabled: true, Active: true,
		Balance: &api.Balance{Left: 40, Limit: 50, ResetsOn: "2026-12-05"},
	}, hunter.Keys[0])
	require.Equal(t, &api.Balance{Left: 50, Limit: 100, ResetsOn: "2026-12-02"}, hunter.Balance, "sum of the active keys")
	require.False(t, hunter.HasToken)
	require.Nil(t, byProvider(list)["apollo"].Balance, "no key")
	require.Nil(t, byProvider(list)["gemini"].Balance, "no balance API")
	require.Equal(t, []string{"env-hunter-key-1", "env-hunter-key-2"}, asked())

	// Cached per key.
	_, apiErr = svc.List(ctx)
	require.Nil(t, apiErr)
	require.Len(t, asked(), 2)

	// An admin key joins the env keys (all active, all summed) and drops the provider's cache.
	_, apiErr = svc.CreateKey(ctx, "hunter", api.CreateKeyRequest{Token: "admin-hunter-key-3"})
	require.Nil(t, apiErr)
	list, apiErr = svc.List(ctx)
	require.Nil(t, apiErr)
	hunter = byProvider(list)["hunter"]
	require.Len(t, hunter.Keys, 3)
	require.True(t, hunter.Keys[0].Active)
	require.True(t, hunter.Keys[1].Active)
	require.NotNil(t, hunter.Keys[1].Balance)
	require.Equal(t, &api.Balance{Left: 140, Limit: 200, ResetsOn: "2026-12-02"}, hunter.Balance, "every key summed")
	require.Len(t, asked(), 5)

	// A provider failure is no balance, not an error, and is retried after the TTL.
	svc.fetchers["hunter"] = func(context.Context, *http.Client, string) (*balance.Balance, error) {
		mu.Lock()
		defer mu.Unlock()
		keys = append(keys, "failed")
		return nil, errors.New("status 401")
	}
	clock = clock.Add(6 * time.Minute)
	list, apiErr = svc.List(ctx)
	require.Nil(t, apiErr)
	require.Nil(t, byProvider(list)["hunter"].Balance)
	require.Len(t, asked(), 8)
}
