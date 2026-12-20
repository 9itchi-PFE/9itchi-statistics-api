package services

import (
	"context"
	"regexp"
	"strings"
	"time"

	"9itchi-statistics-api/core"
	"9itchi-statistics-api/repositories"
	"9itchi-statistics-api/utils"

	"go.uber.org/zap"
)

var (
	uuidShape = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	tagShape  = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	hostShape = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,98}[a-z0-9])?$`)
)

// Per-source counters (table source_metrics): the metrics of a student's steps, split by where they came from.
// The names are those of the global metrics.
var sourceMetricNames = []string{
	metricUserRegistered, metricFirstCV, metricFirstPreferences, metricFirstApplication,
	metricSubscriptionCreated, metricPaymentCompleted, metricRevenueMillimes,
}

const (
	sourceDirect = "direct"
	// maxSubscriptionDays refuses a period that cannot be real, rather than showing it as active for years.
	maxSubscriptionDays = 800
)

// canonicalSources folds the many spellings of one source (the host a visitor came from, the utm_source a link
// carried) into one label; the first entry found in the text wins. Anything else keeps its own name.
var canonicalSources = []struct{ contains, label string }{
	{"google", "google"}, {"bing", "bing"}, {"duckduckgo", "duckduckgo"}, {"yahoo", "yahoo"}, {"ecosia", "ecosia"},
	{"facebook", "facebook"}, {"instagram", "instagram"}, {"linkedin", "linkedin"}, {"youtube", "youtube"},
	{"tiktok", "tiktok"}, {"whatsapp", "whatsapp"}, {"twitter", "twitter"},
	{"chatgpt", "chatgpt"}, {"openai", "chatgpt"}, {"perplexity", "perplexity"}, {"gemini", "gemini"}, {"claude", "claude"},
}

var exactSources = map[string]string{"t.co": "twitter", "x.com": "twitter", "t-co": "twitter", "x-com": "twitter", "fb": "facebook"}

func canonicalSource(s string) string {
	if label, ok := exactSources[s]; ok {
		return label
	}
	for _, c := range canonicalSources {
		if strings.Contains(s, c.contains) {
			return c.label
		}
	}
	return s
}

// sourceOf names where a student came from, from the first_touch of user.registered: the utm_source when the link
// had one, else the referrer's host, else "direct" (a touch with neither); no first_touch at all (an old client)
// is "unknown". Values are checked again here: nothing from an event is trusted.
func sourceOf(payload map[string]any) string {
	touch, ok := payload["first_touch"].(map[string]any)
	if !ok || len(touch) == 0 {
		return repositories.UnknownSource
	}
	if tag, _ := touch["utm_source"].(string); tagShape.MatchString(tag) {
		return canonicalSource(tag)
	}
	if host, _ := touch["referrer"].(string); hostShape.MatchString(host) {
		return canonicalSource(strings.TrimPrefix(host, "www."))
	}
	return sourceDirect
}

func userIDOf(payload map[string]any) (string, bool) {
	id, _ := payload["user_id"].(string)
	if !uuidShape.MatchString(id) {
		return "", false
	}
	return strings.ToLower(id), true
}

// attribute follows a student through the events: it keeps who registered from which source, which steps they
// reached, and counts the steps by source. Events without a valid user id are left alone (they still counted
// globally). Runs in the transaction of consume, after the global metric.
func (s *statisticsService) attribute(ctx context.Context, event string, payload map[string]any, at time.Time) error {
	if s.attr == nil {
		return nil
	}
	userID, ok := userIDOf(payload)
	if !ok {
		return nil
	}
	switch event {
	case core.EventUserRegistered:
		source, fresh, err := s.attr.RegisterStudent(ctx, userID, sourceOf(payload), at)
		if err != nil || !fresh {
			return err
		}
		return s.attr.AddSource(ctx, source, metricUserRegistered, at, 1)
	case core.EventCVFirstImported:
		return s.step(ctx, userID, repositories.StepFirstCV, metricFirstCV, at)
	case core.EventApplicationFirstSent:
		return s.step(ctx, userID, repositories.StepFirstApplication, metricFirstApplication, at)
	case core.EventPreferencesFirstSaved:
		return s.countForSource(ctx, userID, metricFirstPreferences, at, 1)
	case core.EventPaymentCompleted:
		amount := millimesOf(payload["amount_millimes"])
		if amount > 0 {
			source, err := s.attr.RecordPayment(ctx, userID, at, amount)
			if err != nil {
				return err
			}
			if err := s.attr.AddSource(ctx, source, metricRevenueMillimes, at, amount); err != nil {
				return err
			}
			return s.attr.AddSource(ctx, source, metricPaymentCompleted, at, 1)
		}
		return s.countForSource(ctx, userID, metricPaymentCompleted, at, 1)
	case core.EventSubscriptionCreated:
		if err := s.countForSource(ctx, userID, metricSubscriptionCreated, at, 1); err != nil {
			return err
		}
		if from, to, ok := subscriptionPeriod(payload, at); ok {
			return s.attr.AddPeriod(ctx, userID, from, to)
		}
		utils.Logger.Warn("subscription without a readable period", zap.String("event", event))
	}
	return nil
}

func (s *statisticsService) step(ctx context.Context, userID, step, metric string, at time.Time) error {
	source, fresh, err := s.attr.MarkStep(ctx, userID, step, at)
	if err != nil || !fresh {
		return err
	}
	return s.attr.AddSource(ctx, source, metric, at, 1)
}

func (s *statisticsService) countForSource(ctx context.Context, userID, metric string, at time.Time, amount int64) error {
	source, err := s.attr.SourceOf(ctx, userID)
	if err != nil {
		return err
	}
	return s.attr.AddSource(ctx, source, metric, at, amount)
}

// subscriptionPeriod reads when a subscription covers the student: period_start and period_end of the receipt,
// else the day of the event plus duration_days. Not ok when neither gives a believable period.
func subscriptionPeriod(payload map[string]any, at time.Time) (time.Time, time.Time, bool) {
	from, to := at.UTC(), time.Time{}
	if v, _ := payload["period_start"].(string); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			from = t.UTC()
		}
	}
	if v, _ := payload["period_end"].(string); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			to = t.UTC()
		}
	}
	if to.IsZero() {
		if days := millimesOf(payload["duration_days"]); days > 0 {
			to = from.AddDate(0, 0, int(days))
		}
	}
	if !to.After(from) || to.Sub(from) > maxSubscriptionDays*24*time.Hour {
		return time.Time{}, time.Time{}, false
	}
	return from, to, true
}
