package services

import (
	"context"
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
	now := d.now()
	for _, n := range nudgeEmails {
		after := d.NoCVAfter
		if n.nudge == repositories.NudgeEasyApply {
			after = d.EasyApplyAfter
		}
		ids, err := d.Repo.ClaimNudge(ctx, n.nudge, now, after, nudgeWindow, nudgeBatch)
		if err != nil {
			return nil, internalError("claim "+n.nudge+" nudges", err)
		}
		sent := 0
		for _, id := range ids {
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

// nudge sends one nudge to a student whose claim is already made, so it never leaves twice. The student's choice for
// the « onboarding » alerts decides; a refusal stays claimed. A student that cannot be read now has the claim undone
// to be tried at the next run. It reports whether an email was handed to Mailgun.
func (s *notificationService) nudge(ctx context.Context, userID, nudge, kind string) bool {
	release := func() {
		if err := s.activation.Repo.ReleaseNudge(ctx, userID, nudge); err != nil {
			utils.Logger.Warn("nudge claim not released", zap.String("nudge", nudge), zap.Error(err))
		}
	}
	choice, err := s.alertChoice(ctx, userID, core.AlertOnboarding)
	if err != nil {
		release()
		return false
	}
	if !choice.Email {
		return false
	}
	u, err := s.alerts.Users(ctx, userID)
	if err != nil {
		utils.Logger.Warn("nudge not sent: recipient not read", zap.String("nudge", nudge))
		release()
		return false
	}
	if u == nil || u.Email == "" {
		return false
	}
	content, ok := writeEmail(kind, u.Language, s.alerts.FrontendURL, emailDetails{})
	if !ok {
		return false
	}
	text, htmlBody := core.RenderEmail(content)
	if err := s.alerts.Mailer.Mail(ctx, u.Email, content.Subject, text, htmlBody); err != nil {
		utils.Logger.Warn("nudge not sent", zap.String("nudge", nudge))
		return false
	}
	return true
}
