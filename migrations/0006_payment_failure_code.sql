-- +goose Up
-- The bank decline code of a failed payment ('' when there is none). Existing rows keep code ''.
ALTER TABLE payment_failures ADD COLUMN code text NOT NULL DEFAULT '';
ALTER TABLE payment_failures DROP CONSTRAINT payment_failures_pkey;
ALTER TABLE payment_failures ADD PRIMARY KEY (day, stage, reason, code);

-- +goose Down
ALTER TABLE payment_failures DROP CONSTRAINT payment_failures_pkey;
-- Codes collapse: rows of one (day, stage, reason) are summed back.
CREATE TEMP TABLE payment_failures_sum AS
  SELECT day, stage, reason, sum(count)::bigint AS count FROM payment_failures GROUP BY day, stage, reason;
DELETE FROM payment_failures;
ALTER TABLE payment_failures DROP COLUMN code;
INSERT INTO payment_failures (day, stage, reason, count) SELECT day, stage, reason, count FROM payment_failures_sum;
DROP TABLE payment_failures_sum;
ALTER TABLE payment_failures ADD PRIMARY KEY (day, stage, reason);
