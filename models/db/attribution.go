package db

import "time"

// SourceMetric maps table source_metrics.
type SourceMetric struct {
	Source string    `db:"source"`
	Name   string    `db:"name"`
	Day    time.Time `db:"day"`
	Value  int64     `db:"value"`
}

// FunnelRow is the cohort of one source: the students who registered in the range and how many got each step.
type FunnelRow struct {
	Source           string `db:"source"`
	Registered       int64  `db:"registered"`
	FirstCV          int64  `db:"first_cv"`
	FirstApplication int64  `db:"first_application"`
	Paid             int64  `db:"paid"`
	RevenueMillimes  int64  `db:"revenue_millimes"`
}

// DayCount is a number for a day.
type DayCount struct {
	Day   time.Time `db:"day"`
	Value int64     `db:"value"`
}
