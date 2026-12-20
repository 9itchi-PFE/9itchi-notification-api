package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"9itchi-notification-api/core"
	"9itchi-notification-api/models/db"
	"9itchi-notification-api/services/mocks"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var nudgeNow = time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

type nudgeEnv struct {
	*alertEnv
	progress *mocks.ActivationRepository
}

// newNudgeEnv is the alert environment plus the activation progress, with a fixed clock.
func newNudgeEnv() *nudgeEnv {
	e := &nudgeEnv{alertEnv: newAlertEnv(), progress: &mocks.ActivationRepository{}}
	e.user.EmailVerified, e.user.Status = true, "active"
	e.svc = NewNotificationService(e.repo, core.NewChannelFactory(), nil, nil,
		WithAlerts(AlertDeps{
			Prefs: e.prefs, Mailer: e.mail,
			Users:       func(context.Context, string) (*Recipient, error) { return e.user, e.userErr },
			FrontendURL: "https://app.example/",
		}),
		WithActivation(ActivationDeps{Repo: e.progress, NoCVAfter: 24 * time.Hour, EasyApplyAfter: 3 * 24 * time.Hour, Now: func() time.Time { return nudgeNow }}))
	return e
}

func ago(d time.Duration) *time.Time { t := nudgeNow.Add(-d); return &t }

func (e *nudgeEnv) run(t *testing.T) (noCV, easy int) {
	res, apiErr := e.svc.RunActivationNudges(context.Background())
	require.Nil(t, apiErr)
	return res.NoCV, res.EasyApply
}

func TestEventsRecordTheStepsOfTheStudent(t *testing.T) {
	e := newNudgeEnv()
	ctx := context.Background()
	require.NoError(t, e.svc.HandleEvent(ctx, core.EventUserRegistered, map[string]any{"user_id": uid}))
	require.NoError(t, e.svc.HandleEvent(ctx, core.EventCVFirstImported, map[string]any{"user_id": uid}))
	require.NoError(t, e.svc.HandleEvent(ctx, core.EventApplicationFirstSent, map[string]any{"user_id": uid}))
	require.NoError(t, e.svc.HandleEvent(ctx, core.EventCVFirstImported, map[string]any{"user_id": "nope"}))

	r := e.progress.Rows[uid]
	require.NotNil(t, r)
	assert.NotNil(t, r.Registered)
	assert.NotNil(t, r.CVImported)
	assert.NotNil(t, r.Applied)
	assert.Len(t, e.progress.Rows, 1, "an event without a valid user records nothing")
	require.Len(t, e.mail.sent, 1, "the welcome email still leaves")
	assert.Equal(t, "Bienvenue sur 9itchi, Ines !", e.mail.sent[0].subject)
}

func TestARegistrationThatCannotBeRecordedIsRetriedBeforeTheWelcome(t *testing.T) {
	e := newNudgeEnv()
	e.progress.Err = errors.New("database down")
	require.Error(t, e.svc.HandleEvent(context.Background(), core.EventUserRegistered, map[string]any{"user_id": uid}))
	assert.Empty(t, e.mail.sent, "the redelivery sends the welcome, not twice")
}

func TestNoCVNudgeIsSentOnceAfterADay(t *testing.T) {
	e := newNudgeEnv()
	e.progress.Rows = map[string]*mocks.ActivationRow{
		uid:                                    {Registered: ago(25 * time.Hour)},
		"22222222-2222-2222-2222-222222222222": {Registered: ago(23 * time.Hour)},
		"33333333-3333-3333-3333-333333333333": {Registered: ago(48 * time.Hour), CVImported: ago(30 * time.Hour)},
		"44444444-4444-4444-4444-444444444444": {Registered: ago(30 * 24 * time.Hour)},
		"55555555-5555-5555-5555-555555555555": {CVImported: ago(48 * time.Hour)},
	}
	noCV, easy := e.run(t)
	assert.Equal(t, 1, noCV, "only the student without a CV, registered more than a day ago and not too long ago")
	assert.Equal(t, 0, easy)
	require.Len(t, e.mail.sent, 1)
	m := e.mail.sent[0]
	assert.Equal(t, "ines@example.com", m.to)
	assert.Equal(t, "Il ne manque que ton CV", m.subject)
	assert.Contains(t, m.html, `href="https://app.example/resumes/upload"`)
	assert.Contains(t, m.html, `href="https://app.example/settings/alerts"`, "the way to switch it off")

	noCV, _ = e.run(t)
	assert.Equal(t, 0, noCV, "one email per student")
	assert.Len(t, e.mail.sent, 1)

	require.NoError(t, e.svc.HandleEvent(context.Background(), core.EventCVFirstImported, map[string]any{"user_id": "22222222-2222-2222-2222-222222222222"}))
	e.progress.Rows["22222222-2222-2222-2222-222222222222"].Registered = ago(40 * time.Hour)
	noCV, _ = e.run(t)
	assert.Equal(t, 0, noCV, "a CV imported meanwhile ends the nudge")
}

func TestEasyApplyNudgeIsSentOnceToAStudentWithACVAndNoApplication(t *testing.T) {
	e := newNudgeEnv()
	e.progress.Rows = map[string]*mocks.ActivationRow{
		uid:                                    {Registered: ago(10 * 24 * time.Hour), CVImported: ago(4 * 24 * time.Hour)},
		"22222222-2222-2222-2222-222222222222": {CVImported: ago(2 * 24 * time.Hour)},
		"33333333-3333-3333-3333-333333333333": {CVImported: ago(5 * 24 * time.Hour), Applied: ago(24 * time.Hour)},
		"44444444-4444-4444-4444-444444444444": {CVImported: ago(60 * 24 * time.Hour)},
	}
	noCV, easy := e.run(t)
	assert.Equal(t, 0, noCV)
	assert.Equal(t, 1, easy)
	require.Len(t, e.mail.sent, 1)
	assert.Equal(t, "Ton CV est prêt : envoie ta première candidature", e.mail.sent[0].subject)
	assert.Contains(t, e.mail.sent[0].html, `href="https://app.example/jobs"`)

	_, easy = e.run(t)
	assert.Equal(t, 0, easy)
	assert.Len(t, e.mail.sent, 1)
}

func TestNudgesFollowTheOnboardingAlertAndTheLanguage(t *testing.T) {
	e := newNudgeEnv()
	e.progress.Rows = map[string]*mocks.ActivationRow{uid: {Registered: ago(25 * time.Hour)}}
	e.prefs.Rows = map[string]db.AlertPreference{core.AlertOnboarding: {Kind: core.AlertOnboarding, Email: false, InApp: true}}
	noCV, _ := e.run(t)
	assert.Equal(t, 0, noCV)
	assert.Empty(t, e.mail.sent, "the student switched these emails off")
	assert.NotNil(t, e.progress.Rows[uid].NoCVNudged, "and is not asked again")

	e = newNudgeEnv()
	e.user.Language = "ar"
	e.progress.Rows = map[string]*mocks.ActivationRow{uid: {Registered: ago(25 * time.Hour)}}
	e.run(t)
	require.Len(t, e.mail.sent, 1)
	assert.Equal(t, "ينقصك فقط سيرتك الذاتية", e.mail.sent[0].subject)
	assert.Contains(t, e.mail.sent[0].html, `dir="rtl"`)
}

func TestNudgeIsTriedAgainWhenTheStudentCannotBeRead(t *testing.T) {
	e := newNudgeEnv()
	e.progress.Rows = map[string]*mocks.ActivationRow{uid: {Registered: ago(25 * time.Hour)}}
	e.userErr = errors.New("account-api down")
	noCV, _ := e.run(t)
	assert.Equal(t, 0, noCV)
	assert.Equal(t, []string{uid + ":no_cv"}, e.progress.Released)

	e.userErr = nil
	noCV, _ = e.run(t)
	assert.Equal(t, 1, noCV)
	assert.Len(t, e.mail.sent, 1)
}

func TestAFailedSendIsTriedAgainAFewTimesOnly(t *testing.T) {
	e := newNudgeEnv()
	e.progress.Rows = map[string]*mocks.ActivationRow{uid: {Registered: ago(25 * time.Hour)}}
	e.mail.err = errors.New("mailgun down")
	for i := 0; i < nudgeMaxAttempts+3; i++ {
		noCV, _ := e.run(t)
		assert.Equal(t, 0, noCV)
	}
	assert.Len(t, e.mail.sent, nudgeMaxAttempts, "given up after the limit, not a loop")
	assert.Equal(t, nudgeMaxAttempts, e.progress.Rows[uid].NoCVAttempts)

	e = newNudgeEnv()
	e.progress.Rows = map[string]*mocks.ActivationRow{uid: {Registered: ago(25 * time.Hour)}}
	e.mail.err = errors.New("mailgun down")
	e.run(t)
	e.mail.err = nil
	noCV, _ := e.run(t)
	assert.Equal(t, 1, noCV, "the next run sends it")
	e.run(t)
	assert.Len(t, e.mail.sent, 2, "one failed try and one sent, then nothing more")
}

func TestSuspendedOrUnverifiedAccountsGetNoNudgeAndAreNotClaimedAgain(t *testing.T) {
	for name, set := range map[string]func(r *Recipient){
		"suspended":  func(r *Recipient) { r.Status = "suspended" },
		"unverified": func(r *Recipient) { r.EmailVerified = false },
	} {
		e := newNudgeEnv()
		set(e.user)
		e.progress.Rows = map[string]*mocks.ActivationRow{uid: {Registered: ago(25 * time.Hour)}}
		noCV, _ := e.run(t)
		assert.Equal(t, 0, noCV, name)
		assert.Empty(t, e.mail.sent, name)
		assert.NotNil(t, e.progress.Rows[uid].NoCVNudged, name+": the claim stays")
		assert.Empty(t, e.progress.Released, name)

		e.user.Status, e.user.EmailVerified = "active", true
		e.run(t)
		assert.Empty(t, e.mail.sent, name+": not looked at again")
	}
}

func TestAnErasedAccountHasItsProgressDeletedAndDoesNotStarveTheOthers(t *testing.T) {
	e := newNudgeEnv()
	gone := "00000000-0000-0000-0000-000000000001"
	e.progress.Rows = map[string]*mocks.ActivationRow{
		gone: {Registered: ago(40 * time.Hour)},
		uid:  {Registered: ago(25 * time.Hour)},
	}
	e.svc = NewNotificationService(e.repo, core.NewChannelFactory(), nil, nil,
		WithAlerts(AlertDeps{
			Prefs: e.prefs, Mailer: e.mail, FrontendURL: "https://app.example/",
			Users: func(_ context.Context, id string) (*Recipient, error) {
				if id == gone {
					return nil, ErrRecipientGone
				}
				return e.user, nil
			},
		}),
		WithActivation(ActivationDeps{Repo: e.progress, NoCVAfter: 24 * time.Hour, EasyApplyAfter: 72 * time.Hour, Now: func() time.Time { return nudgeNow }}))
	noCV, _ := e.run(t)
	assert.Equal(t, 1, noCV, "the other student is served")
	assert.Equal(t, []string{gone}, e.progress.Forgot)
	assert.NotContains(t, e.progress.Rows, gone)
	assert.Empty(t, e.progress.Released, "not given back")
}

func TestARunOutlivesTheCallerAndGivesBackWhatItCouldNotTry(t *testing.T) {
	e := newNudgeEnv()
	e.progress.Rows = map[string]*mocks.ActivationRow{uid: {Registered: ago(25 * time.Hour)}}
	hungUp, cancel := context.WithCancel(context.Background())
	cancel()
	res, apiErr := e.svc.RunActivationNudges(hungUp)
	require.Nil(t, apiErr)
	assert.Equal(t, 1, res.NoCV, "a caller that disconnected does not strand the claimed rows")
	assert.Len(t, e.mail.sent, 1)

	e = newNudgeEnv()
	second := "ffffffff-ffff-ffff-ffff-ffffffffffff"
	e.progress.Rows = map[string]*mocks.ActivationRow{uid: {Registered: ago(25 * time.Hour)}, second: {Registered: ago(26 * time.Hour)}}
	e.svc = NewNotificationService(e.repo, core.NewChannelFactory(), nil, nil,
		WithAlerts(AlertDeps{Prefs: e.prefs, Mailer: e.mail, Users: func(context.Context, string) (*Recipient, error) {
			time.Sleep(40 * time.Millisecond) // the deadline passes while the first student is served
			return e.user, nil
		}}),
		WithActivation(ActivationDeps{Repo: e.progress, NoCVAfter: 24 * time.Hour, EasyApplyAfter: 72 * time.Hour, RunTimeout: 10 * time.Millisecond, Now: func() time.Time { return nudgeNow }}))
	res, apiErr = e.svc.RunActivationNudges(context.Background())
	require.Nil(t, apiErr)
	assert.Equal(t, 1, res.NoCV, "the student being served is finished")
	assert.Len(t, e.mail.sent, 1)
	assert.Nil(t, e.progress.Rows[second].NoCVNudged, "out of time: the other is given back")
	assert.Zero(t, e.progress.Rows[second].NoCVAttempts, "and not counted as a failure")
}

func TestWithoutMailgunOrProgressNoNudgeLeavesAndNothingIsClaimed(t *testing.T) {
	e := newNudgeEnv()
	e.progress.Rows = map[string]*mocks.ActivationRow{uid: {Registered: ago(25 * time.Hour)}}
	bare := NewNotificationService(e.repo, core.NewChannelFactory(), nil, nil, WithActivation(ActivationDeps{Repo: e.progress, NoCVAfter: time.Hour, EasyApplyAfter: time.Hour, Now: func() time.Time { return nudgeNow }}))
	res, apiErr := bare.RunActivationNudges(context.Background())
	require.Nil(t, apiErr)
	assert.Zero(t, *res)
	assert.Nil(t, e.progress.Rows[uid].NoCVNudged)

	none := NewNotificationService(e.repo, core.NewChannelFactory(), nil, nil)
	res, apiErr = none.RunActivationNudges(context.Background())
	require.Nil(t, apiErr)
	assert.Zero(t, *res)

	e.progress.Err = errors.New("database down")
	_, apiErr = e.svc.RunActivationNudges(context.Background())
	require.NotNil(t, apiErr)
}
