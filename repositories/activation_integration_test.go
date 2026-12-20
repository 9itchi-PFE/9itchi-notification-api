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

	ids, err := repo.ClaimNudge(ctx, NudgeNoCV, now, day, 14*day, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{a}, ids, "b registered too recently, c has a CV")
	ids, err = repo.ClaimNudge(ctx, NudgeNoCV, now, day, 14*day, 10)
	require.NoError(t, err)
	assert.Empty(t, ids, "claimed once")

	require.NoError(t, repo.ReleaseNudge(ctx, a, NudgeNoCV))
	ids, _ = repo.ClaimNudge(ctx, NudgeNoCV, now, day, 14*day, 10)
	assert.Equal(t, []string{a}, ids, "a released claim can be made again")

	require.NoError(t, repo.Record(ctx, a, StepCVImported, now.Add(-1*time.Hour)))
	ids, err = repo.ClaimNudge(ctx, NudgeEasyApply, now, 3*day, 14*day, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{c}, ids, "only the CV older than 3 days")
	require.NoError(t, repo.Record(ctx, c, StepApplied, now))
	require.NoError(t, repo.ReleaseNudge(ctx, c, NudgeEasyApply))
	ids, _ = repo.ClaimNudge(ctx, NudgeEasyApply, now, 3*day, 14*day, 10)
	assert.Empty(t, ids, "an application ends the nudge")

	_, err = repo.ClaimNudge(ctx, "bogus", now, day, day, 1)
	assert.Error(t, err)
}
