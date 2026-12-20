# 9itchi Notification API
Consumes events, stores in-app notifications (Postgres), pushes them live over Ably, sends Mailgun emails (alerts, welcome, receipt, renewal) in fr/en/ar. Port 8087, DB `notifications`. Publishes nothing.

## Conventions (shared by every 9itchi Go service)
- `handlers/` thin (validate, authorize, call service, JSON) -> `services/` all logic, returns `(T, *models.ApiError)` -> `repositories/` only Postgres, plain errors (`ErrNotFound`, `ErrConflict`). Error body `{"error": "..."}`.
- DB calls use `repositories.QueryTimeout`; multi-table writes `Store.WithTx`.
- Schema: add `migrations/NNNN_name.sql` (goose, embedded, runs at startup). Never edit a merged migration.
- Auth: `Authorization: Bearer` AES-GCM-wrapped HS256 JWT (claims `id`, `email`, `role`, `typ`, `exp`; access only). `/internal/*` = `x-api-key` (`INTERNAL_API_KEY`), blocked by nginx.
- Events: exchange `9itchi.events` (topic, routing key = event name), names in `core/events.go`. Durable queue per consumer; handler error = one redelivery, then dropped. Empty `RABBITMQ_URL` = no-op consumer.
- Env only, validated in `utils/config.go`. Common: `PORT`, `ENVIRONMENT`, `DATABASE_URL`, `ITCHI_SECRET_KEY`, `ITCHI_ENCRYPTION_KEY`, `INTERNAL_API_KEY`, `INTERNAL_API_KEY_REQUIRED`. Never log tokens, passwords, PII.
- Tests: `{resource}_test.go`, testify, func-field fakes (no testify/mock), success + error paths. Repo tests: `//go:build integration`, embedded Postgres.
- Check: `gofmt -l .; go build ./... && go vet ./... && go test ./...`; `go test -tags integration -count=1 ./repositories/...`; `golangci-lint run`.

## Routes
- User: `GET /notifications`, `PUT /notifications/:id/read`, `PUT /notifications/read-all`, `GET /notifications/ably-token` (503 without Ably), `GET|PUT /notifications/preferences`.
- Internal: `POST /internal/notifications`, `POST /internal/nudges/activation` (schedule-api; answers `{no_cv, easy_apply}` = emails handed to Mailgun), `DELETE /internal/users/:id`.

## Data, peers, events
- Tables: `notifications` (unique partial `event_id` = dedup), `alert_preferences`, `activation_progress` (one row per student: `registered_at`, `cv_imported_at`, `first_applied_at` = first time wins, plus `no_cv_nudged_at`, `easy_apply_nudged_at` = claimed). Latest `0006_activation.sql`. `notifications_type_check` constraint: a new notification type needs a migration; so does a new alert kind (`alert_preferences_kind_check`).
- Peers: account `GetUser` (email, name, language), email `GetContext` (application, job title/company).
- Consumes (queue `notification-api.events`): `email.opened`, `email.sent` + `email.failed` (scheduled only), `jobs.matched`, `job.closing_soon`, `cv.tips`, `subscription.gifted`, `payment.completed` (receipt), `user.registered` (welcome), `subscription.renewal_due` (`due` | `lapsed`), `support.replied` (chat-api: `{user_id, conversation_id, unread}`, email only). `cv.first_imported` and `application.first_sent` (`{user_id}`) only feed `activation_progress`, as does `user.registered` besides the welcome.
- Providers: `core.Realtime` = Ably if `ABLY_API_KEY` else no-op; `ChannelFactory`: `in_app` always, email (Mailgun) only if `MAILGUN_API_KEY` + `MAILGUN_DOMAIN`.
- Env: `RABBITMQ_URL`, `ABLY_API_KEY`, `MAILGUN_API_KEY`, `MAILGUN_DOMAIN`, `MAILGUN_FROM_EMAIL`, `MAILGUN_API_BASE` (empty = US, EU `https://api.eu.mailgun.net`), `MAILGUN_RATE_LIMIT` (10/s), `MAILGUN_PROMO_TEMPLATE` (empty = off), `PROMO_CODE` (`9ITCHI16`), `ACCOUNT_API_URL`, `EMAIL_API_URL`, `FRONTEND_URL`, `NUDGE_NO_CV_AFTER_HOURS` (24), `NUDGE_APPLY_AFTER_DAYS` (3).

## Domain rules
- Alert kinds `applications`, `matches`, `closing`, `tips`, `onboarding`, each with `email` + `in_app` toggles; all on by default except `tips` email. `onboarding` is email only (the in_app flag is kept but unused).
- Type to kind: `email_opened`, `scheduled_email_sent` -> applications; `new_matching_jobs` -> matches; `saved_job_closing` -> closing; `cv_tip` -> tips.
- Always sent, ignoring prefs: `month_gifted`, scheduled `email_failed`, welcome (+ promo code email via Mailgun stored template `MAILGUN_PROMO_TEMPLATE`, vars `code`, `name`, `lang`, `url`), receipt, renewal reminder (no auto-charge), support reply (email only, no stored notification: the chat has its badge; never the message text).
- Email templates fr/en/ar, fallback fr, ar is RTL with localized month names. One layout (`core.RenderEmail`) in the app's look: Bricolage Grotesque headings, Inter text, ink card shadow, lime logo. The `email_opened` email adds a summary card (company, offer, opened time in Tunis) from `email-api` context + event `opened_at`.
- Activation nudges (email only, kind `onboarding`, switchable in Settings → Alerts, no stored notification): schedule-api calls `POST /internal/nudges/activation` in 08:00-20:00 Tunis. (1) `nudge_no_cv`: registered >= 24 h with no `cv.first_imported`, link `/resumes/upload`. (2) `nudge_easy_apply`: first CV >= 3 days old with no `application.first_sent`, link `/jobs`. Each at most once per student (claimed with `UPDATE ... SKIP LOCKED` before sending, so replicas never double-send). A student who switched `onboarding` off, whose account is `suspended` or whose email is not verified (account-api `status`, `email_verified`) is skipped and stays claimed. An erased account (account-api 404 = `ErrRecipientGone`) has its `activation_progress` row deleted, not released. A failed read of the student or failed Mailgun send gives the claim back and counts as an attempt; after 5 failed attempts the student is left alone. The run uses `context.WithoutCancel` with a 5 min deadline (a caller that hangs up strands nothing; students not reached when time is out are given back without counting). Only within 14 days after due (late deploy/outage), 50 emails per kind per run. Steps are known only from events received since the deploy: no backfill of older students. `email.opened` is published by tracker-api on the first open only; its email already names company, offer and Tunis time, and tells the student to keep applying.
- Ably token: subscribe-only on `user:{id}`, TTL 30 min. Ably failure never blocks the stored row.
- Pending: first real Mailgun send, real Ably check, Arabic proofreading.
