package services

import (
	"context"
	"errors"
	"fmt"
	"time"

	"9itchi-notification-api/core"
	"9itchi-notification-api/models"
	"9itchi-notification-api/models/api"
	"9itchi-notification-api/repositories"
	"9itchi-notification-api/utils"

	"go.uber.org/zap"
)

const (
	// nudgeBatch caps the emails of one kind per run: Mailgun is rate limited and a run repeats every tick.
	nudgeBatch = 50
	// nudgeWindow is how long after its due time a nudge is still worth sending. A student who waited longer (an
	// outage, a late deploy) is not told « you registered yesterday » weeks later.
	nudgeWindow = 14 * 24 * time.Hour
	// nudgeMaxAttempts is how many failed sends a student gets before being left alone; schedule-api asks at most
	// hourly, so a broken Mailgun or account-api costs a few hours of tries, not a loop.
	nudgeMaxAttempts = 5
	// nudgeRunTimeout bounds one run, nudgeSettleTimeout the bookkeeping after each send.
	nudgeRunTimeout    = 5 * time.Minute
	nudgeSettleTimeout = 10 * time.Second
	// accountSuspended is the status account-api gives a suspended account.
	accountSuspended = "suspended"
)

// ActivationDeps is what the activation nudges need. Without Repo nothing is recorded and no nudge leaves.
type ActivationDeps struct {
	Repo repositories.ActivationRepository
	// NoCVAfter is how long a registered student may stay without a CV before the first nudge.
	NoCVAfter time.Duration
	// EasyApplyAfter is how long a student with a CV may stay without an application before the second nudge.
	EasyApplyAfter time.Duration
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// RunTimeout bounds one run of the nudges; nudgeRunTimeout when zero.
	RunTimeout time.Duration
}

// WithActivation gives the service the progress of the students and the delays of the nudges.
func WithActivation(deps ActivationDeps) Option {
	return func(s *notificationService) { s.activation = deps }
}

func (d ActivationDeps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// tracked wraps the handler of an event (nil = none): the step is recorded first, so a student who reached it is
// never nudged for it, then next runs. Recording is idempotent, so a replay changes nothing.
func (s *notificationService) tracked(step string, next func(ctx context.Context, payload map[string]any) error) func(ctx context.Context, payload map[string]any) error {
	return func(ctx context.Context, payload map[string]any) error {
		if userID, _ := payload["user_id"].(string); s.activation.Repo != nil && uuidRe.MatchString(userID) {
			if err := s.activation.Repo.Record(ctx, userID, step, s.activation.now()); err != nil {
				return fmt.Errorf("activation step %s not recorded", step)
			}
		}
		if next == nil {
			return nil
		}
		return next(ctx, payload)
	}
}

// nudgeEmails maps each nudge to the kind of email it sends.
var nudgeEmails = []struct{ nudge, email string }{
	{repositories.NudgeNoCV, emailNudgeNoCV},
	{repositories.NudgeEasyApply, emailNudgeEasyApply},
}

func (s *notificationService) RunActivationNudges(ctx context.Context) (*api.ActivationNudgesResponse, *models.ApiError) {
	res := &api.ActivationNudgesResponse{}
	d := s.activation
	if d.Repo == nil || s.alerts.Mailer == nil || s.alerts.Users == nil {
		return res, nil
	}
	// A claim is made before its email leaves: the whole run goes on if the caller hangs up, or rows stay claimed
	// with nothing sent. The deadline keeps it bounded.
	timeout := d.RunTimeout
	if timeout <= 0 {
		timeout = nudgeRunTimeout
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	now := d.now()
	for _, n := range nudgeEmails {
		after := d.NoCVAfter
		if n.nudge == repositories.NudgeEasyApply {
			after = d.EasyApplyAfter
		}
		ids, err := d.Repo.ClaimNudge(ctx, n.nudge, now, after, nudgeWindow, nudgeBatch, nudgeMaxAttempts)
		if err != nil {
			return nil, internalError("claim "+n.nudge+" nudges", err)
		}
		sent := 0
		for _, id := range ids {
			if ctx.Err() != nil {
				// Out of time: claimed but never tried, so they go back without counting as a failure.
				s.releaseNudge(ctx, id, n.nudge, false)
				continue
			}
			if s.nudge(ctx, id, n.nudge, n.email) {
				sent++
			}
		}
		if n.nudge == repositories.NudgeNoCV {
			res.NoCV = sent
		} else {
			res.EasyApply = sent
		}
	}
	return res, nil
}

// settling runs the bookkeeping after a send on a context that outlives the run's deadline.
func settling(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), nudgeSettleTimeout)
}

// releaseNudge gives a claim back so a later run takes the student again; failed counts it against the retry limit.
func (s *notificationService) releaseNudge(ctx context.Context, userID, nudge string, failed bool) {
	ctx, cancel := settling(ctx)
	defer cancel()
	if err := s.activation.Repo.ReleaseNudge(ctx, userID, nudge, failed); err != nil {
		utils.Logger.Warn("nudge claim not released", zap.String("nudge", nudge), zap.Error(err))
	}
}

// nudge sends one nudge to a student whose claim is already made, so it never leaves twice. It reports whether an
// email was handed to Mailgun.
//   - A student who switched the « onboarding » emails off, whose account is suspended or whose address is not
//     verified is skipped; the claim stays, so they are not looked at again.
//   - An account that no longer exists has its progress deleted.
//   - A failure to read the choice or the student, or to send, gives the claim back; after nudgeMaxAttempts failures
//     the student is left alone.
func (s *notificationService) nudge(ctx context.Context, userID, nudge, kind string) bool {
	choice, err := s.alertChoice(ctx, userID, core.AlertOnboarding)
	if err != nil {
		s.releaseNudge(ctx, userID, nudge, true)
		return false
	}
	if !choice.Email {
		return false
	}
	u, err := s.alerts.Users(ctx, userID)
	if errors.Is(err, ErrRecipientGone) {
		sctx, cancel := settling(ctx)
		defer cancel()
		if err := s.activation.Repo.Forget(sctx, userID); err != nil {
			utils.Logger.Warn("progress of an erased account not deleted", zap.Error(err))
		}
		return false
	}
	if err != nil {
		utils.Logger.Warn("nudge not sent: recipient not read", zap.String("nudge", nudge))
		s.releaseNudge(ctx, userID, nudge, true)
		return false
	}
	if u == nil || u.Email == "" || u.Status == accountSuspended || !u.EmailVerified {
		return false
	}
	content, ok := writeEmail(kind, u.Language, s.alerts.FrontendURL, emailDetails{})
	if !ok {
		return false
	}
	text, htmlBody := core.RenderEmail(content)
	if err := s.alerts.Mailer.Mail(ctx, u.Email, content.Subject, text, htmlBody); err != nil {
		utils.Logger.Warn("nudge not sent", zap.String("nudge", nudge))
		s.releaseNudge(ctx, userID, nudge, true)
		return false
	}
	return true
}
