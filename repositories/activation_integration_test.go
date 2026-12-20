//go:build integration

package repositories

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestActivationProgressAndNudgeClaims(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	repo := NewActivationRepository(store)
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	const a, b, c = "00000000-0000-4000-8000-0000000000a1", "00000000-0000-4000-8000-0000000000a2", "00000000-0000-4000-8000-0000000000a3"
	day := 24 * time.Hour

	require.NoError(t, repo.Record(ctx, a, StepRegistered, now.Add(-30*time.Hour)))
	require.NoError(t, repo.Record(ctx, a, StepRegistered, now), "the first time wins")
	require.NoError(t, repo.Record(ctx, b, StepRegistered, now.Add(-2*time.Hour)))
	require.NoError(t, repo.Record(ctx, c, StepCVImported, now.Add(-4*day)), "a step before the registration was seen")
	require.Error(t, repo.Record(ctx, a, "bogus", now))

	ids, err := repo.ClaimNudge(ctx, NudgeNoCV, now, day, 14*day, 10, 3)
	require.NoError(t, err)
	assert.Equal(t, []string{a}, ids, "b registered too recently, c has a CV")
	ids, err = repo.ClaimNudge(ctx, NudgeNoCV, now, day, 14*day, 10, 3)
	require.NoError(t, err)
	assert.Empty(t, ids, "claimed once")

	require.NoError(t, repo.ReleaseNudge(ctx, a, NudgeNoCV, false))
	ids, _ = repo.ClaimNudge(ctx, NudgeNoCV, now, day, 14*day, 10, 3)
	assert.Equal(t, []string{a}, ids, "a released claim can be made again")

	require.NoError(t, repo.Record(ctx, a, StepCVImported, now.Add(-1*time.Hour)))
	ids, err = repo.ClaimNudge(ctx, NudgeEasyApply, now, 3*day, 14*day, 10, 3)
	require.NoError(t, err)
	assert.Equal(t, []string{c}, ids, "only the CV older than 3 days")
	require.NoError(t, repo.Record(ctx, c, StepApplied, now))
	require.NoError(t, repo.ReleaseNudge(ctx, c, NudgeEasyApply, false))
	ids, _ = repo.ClaimNudge(ctx, NudgeEasyApply, now, 3*day, 14*day, 10, 3)
	assert.Empty(t, ids, "an application ends the nudge")

	_, err = repo.ClaimNudge(ctx, "bogus", now, day, day, 1, 3)
	assert.Error(t, err)

	// A failed send is given back and counted; after maxAttempts the student is not claimed again.
	const d = "00000000-0000-4000-8000-0000000000a4"
	require.NoError(t, repo.Record(ctx, d, StepRegistered, now.Add(-30*time.Hour)))
	for i := 0; i < 3; i++ {
		ids, err = repo.ClaimNudge(ctx, NudgeNoCV, now, day, 14*day, 10, 3)
		require.NoError(t, err)
		require.Equal(t, []string{d}, ids, "try %d", i)
		require.NoError(t, repo.ReleaseNudge(ctx, d, NudgeNoCV, true))
	}
	ids, _ = repo.ClaimNudge(ctx, NudgeNoCV, now, day, 14*day, 10, 3)
	assert.Empty(t, ids, "given up after 3 failures")

	// Forget deletes the row.
	require.NoError(t, repo.Forget(ctx, d))
	var n int
	require.NoError(t, store.Conn(ctx).QueryRow(ctx, `SELECT count(*) FROM activation_progress WHERE user_id = $1`, d).Scan(&n))
	assert.Zero(t, n)
	require.NoError(t, repo.Forget(ctx, d), "forgetting twice is not an error")
}
