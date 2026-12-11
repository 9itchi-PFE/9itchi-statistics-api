package db

import "time"

// Metric maps table metrics.
type Metric struct {
	Name  string    `db:"name"`
	Day   time.Time `db:"day"`
	Value int64     `db:"value"`
}

// PaymentFailure maps table payment_failures; Count is summed over days when the repository groups them.
type PaymentFailure struct {
	Stage  string `db:"stage"`
	Reason string `db:"reason"`
	Code   string `db:"code"`
	Count  int64  `db:"count"`
}
