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
	nudgeColumns = map[string]string{NudgeNoCV: "no_cv_nudged_at", NudgeEasyApply: "easy_apply_nudged_at"}
)

// ActivationRepository is the only layer that touches PostgreSQL for the activation progress of a student.
type ActivationRepository interface {
	// Record notes that userID reached step. The first time wins: a step recorded again, or late, changes nothing.
	Record(ctx context.Context, userID, step string, at time.Time) error
	// ClaimNudge marks the nudge as sent for up to limit students who deserve it and returns their ids. A student is
	// claimed once, even by several instances at the same time.
	//   - NudgeNoCV: registered in [now-maxAge, now-after] and no CV yet.
	//   - NudgeEasyApply: first CV in [now-maxAge, now-after] and no application yet.
	ClaimNudge(ctx context.Context, nudge string, now time.Time, after, maxAge time.Duration, limit int) ([]string, error)
	// ReleaseNudge undoes a claim whose email could not be prepared, so a later run tries again.
	ReleaseNudge(ctx context.Context, userID, nudge string) error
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

func (r *activationRepository) ClaimNudge(ctx context.Context, nudge string, now time.Time, after, maxAge time.Duration, limit int) ([]string, error) {
	var where string
	switch nudge {
	case NudgeNoCV:
		where = `registered_at <= $1 AND registered_at >= $2 AND cv_imported_at IS NULL AND no_cv_nudged_at IS NULL`
	case NudgeEasyApply:
		where = `cv_imported_at <= $1 AND cv_imported_at >= $2 AND first_applied_at IS NULL AND easy_apply_nudged_at IS NULL`
	default:
		return nil, fmt.Errorf("unknown nudge %q", nudge)
	}
	order := map[string]string{NudgeNoCV: "registered_at", NudgeEasyApply: "cv_imported_at"}[nudge]
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	rows, err := r.store.Conn(ctx).Query(ctx, `
		UPDATE activation_progress SET `+nudgeColumns[nudge]+` = $3, updated_at = now()
		WHERE user_id IN (SELECT user_id FROM activation_progress WHERE `+where+` ORDER BY `+order+` LIMIT $4 FOR UPDATE SKIP LOCKED)
		RETURNING user_id`,
		now.Add(-after), now.Add(-after-maxAge), now, limit)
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

func (r *activationRepository) ReleaseNudge(ctx context.Context, userID, nudge string) error {
	col, ok := nudgeColumns[nudge]
	if !ok {
		return fmt.Errorf("unknown nudge %q", nudge)
	}
	ctx, cancel := QueryTimeout(ctx)
	defer cancel()
	_, err := r.store.Conn(ctx).Exec(ctx, `UPDATE activation_progress SET `+col+` = NULL, updated_at = now() WHERE user_id = $1`, userID)
	return MapError(err)
}
