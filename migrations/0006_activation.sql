-- +goose Up
-- Where each student is on the way to a first application, kept here from the events this service already reads
-- (registration, first CV, first application) so the nudges never ask another service. One row per student; each
-- nudge is sent once: its column says when it was claimed.
CREATE TABLE activation_progress (
  user_id uuid PRIMARY KEY,
  registered_at timestamptz,
  cv_imported_at timestamptz,
  first_applied_at timestamptz,
  no_cv_nudged_at timestamptz,
  easy_apply_nudged_at timestamptz,
  -- Sends that failed and were given back; a nudge is claimed again only while this is under the limit.
  no_cv_attempts int NOT NULL DEFAULT 0,
  easy_apply_attempts int NOT NULL DEFAULT 0,
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX activation_progress_no_cv_idx ON activation_progress (registered_at)
  WHERE cv_imported_at IS NULL AND no_cv_nudged_at IS NULL;
CREATE INDEX activation_progress_easy_apply_idx ON activation_progress (cv_imported_at)
  WHERE first_applied_at IS NULL AND easy_apply_nudged_at IS NULL;

-- The nudges are one more kind of alert the student can switch off.
ALTER TABLE alert_preferences DROP CONSTRAINT alert_preferences_kind_check;
ALTER TABLE alert_preferences ADD CONSTRAINT alert_preferences_kind_check CHECK (kind IN ('applications', 'matches', 'closing', 'tips', 'onboarding'));

-- +goose Down
DELETE FROM alert_preferences WHERE kind = 'onboarding';
ALTER TABLE alert_preferences DROP CONSTRAINT alert_preferences_kind_check;
ALTER TABLE alert_preferences ADD CONSTRAINT alert_preferences_kind_check CHECK (kind IN ('applications', 'matches', 'closing', 'tips'));
DROP TABLE activation_progress;
