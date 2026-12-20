package repositories

import (
	"context"
	"fmt"
	"time"
)

// Steps a student goes through, as recorded by Record.
const (
	StepRegistered = "registered"
	StepCVImported = "cv_imported"
	StepApplied    = "applied"
)

// Nudges sent at most once per student, as claimed by ClaimNudge.
const (
	NudgeNoCV      = "no_cv"
	NudgeEasyApply = "easy_apply"
)

// stepColumns and nudgeColumns are the allow-lists of columns the queries below may write.
var (
	stepColumns  = map[string]string{StepRegistered: "registered_at", StepCVImported: "cv_imported_at", StepApplied: "first_applied_at"}
	nudgeColumns = map[string]struct{ at, attempts string }{
		NudgeNoCV:      {"no_cv_nudged_at", "no_cv_attempts"},
		NudgeEasyApply: {"easy_apply_nudged_at", "easy_apply_attempts"},
	}
)

// ActivationRepository is the only layer that touches PostgreSQL for the activation progress of a student.
type ActivationRepository interface {
	// Record notes that userID reached step. The first time wins: a step recorded again, or late, changes nothing.
	Record(ctx context.Context, userID, step string, at time.Time) error
	// ClaimNudge marks the nudge as sent for up to limit students who deserve it and returns their ids. A student is
	// claimed once, even by several instances at the same time, and not again once maxAttempts sends failed.
	//   - NudgeNoCV: registered in [now-maxAge, now-after] and no CV yet.
	//   - NudgeEasyApply: first CV in [now-maxAge, now-after] and no application yet.
	ClaimNudge(ctx context.Context, nudge string, now time.Time, after, maxAge time.Duration, limit, maxAttempts int) ([]string, error)
	// ReleaseNudge undoes a claim so a later run claims the student again. failed counts it as a failed send; a claim
	// that was only never tried (the run ran out of time) is not counted.
	ReleaseNudge(ctx context.Context, userID, nudge string, failed bool) error
	// Forget deletes what is kept about a student who no longer exists.
	Forget(ctx context.Context, userID string) error
}

type activationRepository struct {
	store *Store
}

func NewActivationRepository(store *Store) ActivationRepository {
	return &activationRepository{store: store}
}

func (r *activationRepository) Record(ctx context.Context, userID, step string, at time.Time) error {
	col, ok := stepColumns[step]
	if !ok {
		return fmt.Errorf("unknown activation step %q", step)
	}
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	_, err := r.store.Conn(ctx).Exec(ctx, `
		INSERT INTO activation_progress (user_id, `+col+`) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET `+col+` = COALESCE(activation_progress.`+col+`, EXCLUDED.`+col+`), updated_at = now()`,
		userID, at)
	return MapError(err)
}

func (r *activationRepository) ClaimNudge(ctx context.Context, nudge string, now time.Time, after, maxAge time.Duration, limit, maxAttempts int) ([]string, error) {
	cols, ok := nudgeColumns[nudge]
	var where string
	switch nudge {
	case NudgeNoCV:
		where = `registered_at <= $1 AND registered_at >= $2 AND cv_imported_at IS NULL`
	case NudgeEasyApply:
		where = `cv_imported_at <= $1 AND cv_imported_at >= $2 AND first_applied_at IS NULL`
	}
	if !ok || where == "" {
		return nil, fmt.Errorf("unknown nudge %q", nudge)
	}
	where += ` AND ` + cols.at + ` IS NULL AND ` + cols.attempts + ` < $5`
	order := map[string]string{NudgeNoCV: "registered_at", NudgeEasyApply: "cv_imported_at"}[nudge]
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	rows, err := r.store.Conn(ctx).Query(ctx, `
		UPDATE activation_progress SET `+cols.at+` = $3, updated_at = now()
		WHERE user_id IN (SELECT user_id FROM activation_progress WHERE `+where+` ORDER BY `+order+` LIMIT $4 FOR UPDATE SKIP LOCKED)
		RETURNING user_id`,
		now.Add(-after), now.Add(-after-maxAge), now, limit, maxAttempts)
	if err != nil {
		return nil, MapError(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, MapError(err)
		}
		ids = append(ids, id)
	}
	return ids, MapError(rows.Err())
}

func (r *activationRepository) ReleaseNudge(ctx context.Context, userID, nudge string, failed bool) error {
	cols, ok := nudgeColumns[nudge]
	if !ok {
		return fmt.Errorf("unknown nudge %q", nudge)
	}
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	_, err := r.store.Conn(ctx).Exec(ctx, `
		UPDATE activation_progress SET `+cols.at+` = NULL, `+cols.attempts+` = `+cols.attempts+` + $2, updated_at = now()
		WHERE user_id = $1`, userID, map[bool]int{true: 1, false: 0}[failed])
	return MapError(err)
}

func (r *activationRepository) Forget(ctx context.Context, userID string) error {
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	_, err := r.store.Conn(ctx).Exec(ctx, `DELETE FROM activation_progress WHERE user_id = $1`, userID)
	return MapError(err)
}
