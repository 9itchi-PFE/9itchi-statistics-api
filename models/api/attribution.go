package api

// SourceMetrics are the counters of one source over the range, like DashboardResponse.Metrics.
type SourceMetrics struct {
	Source  string                   `json:"source"`
	Metrics map[string]MetricSummary `json:"metrics"`
}

// SourcesResponse is GET /admin/statistics/sources: the daily counters split by source, biggest source first
// (by registrations, then name). "unknown" = accounts whose registration carried no first touch, "direct" = a
// visit with no referrer and no campaign tag, "other" = past the 50 sources kept apart.
type SourcesResponse struct {
	From    string          `json:"from"`
	To      string          `json:"to"`
	Sources []SourceMetrics `json:"sources"`
}

// FunnelStep is a count and its share of the registered students (null when none registered).
type FunnelStep struct {
	Count int64    `json:"count"`
	Rate  *float64 `json:"rate"`
}

// FunnelSource is the cohort of one source: students who registered in the range, and how many ever got each step
// (even after the range ended).
type FunnelSource struct {
	Source           string     `json:"source"`
	Registered       int64      `json:"registered"`
	FirstCV          FunnelStep `json:"first_cv"`
	FirstApplication FunnelStep `json:"first_application"`
	Paid             FunnelStep `json:"paid"`
	RevenueMillimes  int64      `json:"revenue_millimes"`
}

// SetRates fills each step's share of the registered students; none when nobody registered.
func (f *FunnelSource) SetRates() {
	if f.Registered == 0 {
		return
	}
	for _, step := range []*FunnelStep{&f.FirstCV, &f.FirstApplication, &f.Paid} {
		rate := float64(step.Count) / float64(f.Registered)
		step.Rate = &rate
	}
}

// FunnelResponse is GET /admin/statistics/funnel: registered -> first CV -> first application -> payment, per source
// and in total. A student who registered before the funnel was tracked has no source and is not in it.
type FunnelResponse struct {
	From    string         `json:"from"`
	To      string         `json:"to"`
	Total   FunnelSource   `json:"total"`
	Sources []FunnelSource `json:"sources"`
}

// ActiveSubscriptionsResponse is GET /admin/statistics/active-subscriptions: how many students had a paid
// subscription running at the end of each UTC day (a student counts once), and right now.
type ActiveSubscriptionsResponse struct {
	From    string        `json:"from"`
	To      string        `json:"to"`
	Current int64         `json:"current"`
	Series  []MetricPoint `json:"series"`
}
