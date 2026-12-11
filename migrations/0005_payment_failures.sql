-- +goose Up
-- Failed payments per day, by where it failed (stage) and why (reason). Counters only: no user, no payment id.
CREATE TABLE payment_failures (
  day date NOT NULL,
  stage text NOT NULL,
  reason text NOT NULL,
  count bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (day, stage, reason)
);

-- +goose Down
DROP TABLE payment_failures;
