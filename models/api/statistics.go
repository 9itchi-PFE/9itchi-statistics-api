package api

import "time"

type EventRequest struct {
	Type string     `json:"type" binding:"required"`
	TS   *time.Time `json:"ts"`
}

type EventResponse struct {
	Name  string `json:"name"`
	Day   string `json:"day"`
	Value int64  `json:"value"`
}

type DateRangeQuery struct {
	From string
	To   string
}

type MetricPoint struct {
	Day   string `json:"day"`
	Value int64  `json:"value"`
}

type MetricSummary struct {
	Total  int64         `json:"total"`
	Series []MetricPoint `json:"series"`
}

type DashboardResponse struct {
	From    string                   `json:"from"`
	To      string                   `json:"to"`
	Metrics map[string]MetricSummary `json:"metrics"`
}

type PaymentDay struct {
	Day       string `json:"day"`
	Completed int64  `json:"completed"`
	Failed    int64  `json:"failed"`
	Abandoned int64  `json:"abandoned"`
}

type PaymentStageCount struct {
	Stage string `json:"stage"`
	Count int64  `json:"count"`
}

type PaymentReasonCount struct {
	Reason string `json:"reason"`
	Count  int64  `json:"count"`
}

type PaymentCodeCount struct {
	Code  string `json:"code"`
	Count int64  `json:"count"`
}

type PaymentsResponse struct {
	From        string               `json:"from"`
	To          string               `json:"to"`
	Completed   int64                `json:"completed"`
	Failed      int64                `json:"failed"`
	Abandoned   int64                `json:"abandoned"`
	SuccessRate *float64             `json:"success_rate"`
	Days        []PaymentDay         `json:"days"`
	ByStage     []PaymentStageCount  `json:"by_stage"`
	ByReason    []PaymentReasonCount `json:"by_reason"`
	ByCode      []PaymentCodeCount   `json:"by_code"`
}
