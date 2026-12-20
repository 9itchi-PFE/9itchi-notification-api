package mocks

import (
	"context"
	"sort"
	"time"

	"9itchi-notification-api/repositories"
)

// ActivationRow is what ActivationRepository keeps about one student. A nil time is a step not reached or a nudge
// not sent.
type ActivationRow struct {
	Registered, CVImported, Applied, NoCVNudged, EasyApplyNudged *time.Time
	// NoCVAttempts and EasyApplyAttempts count the failed sends given back.
	NoCVAttempts, EasyApplyAttempts int
}

// ActivationRepository is an in-memory repositories.ActivationRepository that follows its contract. Err makes every
// call fail.
type ActivationRepository struct {
	Rows     map[string]*ActivationRow
	Err      error
	Released []string
	Forgot   []string
}

func (m *ActivationRepository) row(userID string) *ActivationRow {
	if m.Rows == nil {
		m.Rows = map[string]*ActivationRow{}
	}
	if m.Rows[userID] == nil {
		m.Rows[userID] = &ActivationRow{}
	}
	return m.Rows[userID]
}

func (m *ActivationRepository) Record(_ context.Context, userID, step string, at time.Time) error {
	if m.Err != nil {
		return m.Err
	}
	r := m.row(userID)
	field := map[string]**time.Time{repositories.StepRegistered: &r.Registered, repositories.StepCVImported: &r.CVImported, repositories.StepApplied: &r.Applied}[step]
	if *field == nil {
		*field = &at
	}
	return nil
}

func (m *ActivationRepository) ClaimNudge(_ context.Context, nudge string, now time.Time, after, maxAge time.Duration, limit, maxAttempts int) ([]string, error) {
	if m.Err != nil {
		return nil, m.Err
	}
	due := func(t *time.Time) bool {
		return t != nil && !t.After(now.Add(-after)) && !t.Before(now.Add(-after-maxAge))
	}
	var ids []string
	order := make([]string, 0, len(m.Rows))
	for id := range m.Rows {
		order = append(order, id)
	}
	sort.Strings(order)
	for _, id := range order {
		r := m.Rows[id]
		if len(ids) == limit {
			break
		}
		switch {
		case nudge == repositories.NudgeNoCV && due(r.Registered) && r.CVImported == nil && r.NoCVNudged == nil && r.NoCVAttempts < maxAttempts:
			r.NoCVNudged = &now
		case nudge == repositories.NudgeEasyApply && due(r.CVImported) && r.Applied == nil && r.EasyApplyNudged == nil && r.EasyApplyAttempts < maxAttempts:
			r.EasyApplyNudged = &now
		default:
			continue
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (m *ActivationRepository) ReleaseNudge(_ context.Context, userID, nudge string, failed bool) error {
	if m.Err != nil {
		return m.Err
	}
	r := m.row(userID)
	n := 0
	if failed {
		n = 1
	}
	if nudge == repositories.NudgeNoCV {
		r.NoCVNudged = nil
		r.NoCVAttempts += n
	} else {
		r.EasyApplyNudged = nil
		r.EasyApplyAttempts += n
	}
	m.Released = append(m.Released, userID+":"+nudge)
	return nil
}

func (m *ActivationRepository) Forget(_ context.Context, userID string) error {
	if m.Err != nil {
		return m.Err
	}
	delete(m.Rows, userID)
	m.Forgot = append(m.Forgot, userID)
	return nil
}
