-- +goose Up
-- Attribution: where each student came from and how far they went. A student is a bare user id (no name, no email);
-- the row is made by the first event about them, whichever comes first. source stays NULL until user.registered.
CREATE TABLE students (
  user_id uuid PRIMARY KEY,
  source text NULL,
  registered_day date NULL,
  first_cv_day date NULL,
  first_application_day date NULL,
  first_paid_day date NULL,
  revenue_millimes bigint NOT NULL DEFAULT 0
);
CREATE INDEX students_source ON students (source);
CREATE INDEX students_registered_day ON students (registered_day) WHERE registered_day IS NOT NULL;

-- The daily counters of metrics, split by source.
CREATE TABLE source_metrics (
  source text NOT NULL,
  name text NOT NULL,
  day date NOT NULL,
  value bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (source, name, day)
);
CREATE INDEX source_metrics_day ON source_metrics (day);

-- When each paid subscription covers the student, to know how many are active on a day (a student counts once).
CREATE TABLE subscription_periods (
  user_id uuid NOT NULL,
  starts_at timestamptz NOT NULL,
  ends_at timestamptz NOT NULL,
  PRIMARY KEY (user_id, starts_at, ends_at),
  CHECK (ends_at > starts_at)
);
CREATE INDEX subscription_periods_ends_at ON subscription_periods (ends_at);

-- +goose Down
DROP TABLE subscription_periods;
DROP TABLE source_metrics;
DROP TABLE students;
