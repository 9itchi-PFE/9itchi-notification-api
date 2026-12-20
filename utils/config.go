package utils

import (
	"fmt"
	"strings"

	"github.com/spf13/viper"
)

type AppConfig struct {
	Port        int
	Environment string
	// DatabaseURL is the PostgreSQL connection string (env DATABASE_URL). Never log it.
	DatabaseURL string
	// SecretKey signs JWTs (HS256), EncryptionKey wraps them with AES-GCM. Shared by every service.
	SecretKey     string
	EncryptionKey string
	// InternalAPIKey is the shared secret for service-to-service calls (env INTERNAL_API_KEY).
	InternalAPIKey string
	// InternalAPIKeyRequired (env INTERNAL_API_KEY_REQUIRED, default true); false = log and allow.
	InternalAPIKeyRequired bool
	RabbitMQURL            string
	// AblyAPIKey (env ABLY_API_KEY, optional) enables live push and the token endpoint. Never log it.
	AblyAPIKey string
	// Mailgun (all optional, never log): the email channel is enabled only when MailgunAPIKey and MailgunDomain are set.
	// MailgunAPIBase empty = US region; https://api.eu.mailgun.net for EU. MailgunFromEmail empty = "9itchi <no-reply@DOMAIN>".
	MailgunAPIKey    string
	MailgunDomain    string
	MailgunFromEmail string
	MailgunAPIBase   string
	MailgunRateLimit int
	// MailgunPromoTemplate (env MAILGUN_PROMO_TEMPLATE) is the Mailgun template that sends PromoCode (env PROMO_CODE,
	// default 9ITCHI16) to every new account; empty = no promo email.
	MailgunPromoTemplate string
	PromoCode            string
	// Peer service base URLs.
	AccountAPIURL string
	EmailAPIURL   string
	// FrontendURL is where the links of the emails lead (env FRONTEND_URL).
	FrontendURL string
	// NudgeNoCVAfterHours (env NUDGE_NO_CV_AFTER_HOURS, default 24) is how long a registered student may stay without a
	// CV before the "import your CV" email; NudgeApplyAfterDays (env NUDGE_APPLY_AFTER_DAYS, default 3) how long one
	// with a CV may stay without an application before the "send your first application" email.
	NudgeNoCVAfterHours int
	NudgeApplyAfterDays int
}

// LoadConfig loads configuration from environment variables.
func LoadConfig() AppConfig {
	defer lockConfig()()
	viper.AutomaticEnv()
	return AppConfig{
		Port:                   getIntWithDefault("PORT", 8087),
		Environment:            getStringWithDefault("ENVIRONMENT", "development"),
		DatabaseURL:            getStringWithDefault("DATABASE_URL", "postgres://postgres:postgres@localhost:5432/notifications?sslmode=disable"),
		SecretKey:              getStringWithDefault("ITCHI_SECRET_KEY", ""),
		EncryptionKey:          getStringWithDefault("ITCHI_ENCRYPTION_KEY", ""),
		InternalAPIKey:         getStringWithDefault("INTERNAL_API_KEY", ""),
		InternalAPIKeyRequired: getBoolWithDefault("INTERNAL_API_KEY_REQUIRED", true),
		RabbitMQURL:            getStringWithDefault("RABBITMQ_URL", ""),
		AblyAPIKey:             getStringWithDefault("ABLY_API_KEY", ""),
		MailgunAPIKey:          getStringWithDefault("MAILGUN_API_KEY", ""),
		MailgunDomain:          getStringWithDefault("MAILGUN_DOMAIN", ""),
		MailgunFromEmail:       getStringWithDefault("MAILGUN_FROM_EMAIL", ""),
		MailgunAPIBase:         getStringWithDefault("MAILGUN_API_BASE", ""),
		MailgunRateLimit:       getIntWithDefault("MAILGUN_RATE_LIMIT", 10),
		MailgunPromoTemplate:   getStringWithDefault("MAILGUN_PROMO_TEMPLATE", ""),
		PromoCode:              getStringWithDefault("PROMO_CODE", "9ITCHI16"),
		AccountAPIURL:          getStringWithDefault("ACCOUNT_API_URL", "http://9itchi-account-api:8081"),
		EmailAPIURL:            getStringWithDefault("EMAIL_API_URL", "http://9itchi-email-api:8085"),
		FrontendURL:            getStringWithDefault("FRONTEND_URL", "http://localhost:3000"),
		NudgeNoCVAfterHours:    getIntWithDefault("NUDGE_NO_CV_AFTER_HOURS", 24),
		NudgeApplyAfterDays:    getIntWithDefault("NUDGE_APPLY_AFTER_DAYS", 3),
	}
}

// Validate fails fast on an unusable config. Only variable names are reported, never values.
func (c AppConfig) Validate() error {
	if c.Port < 1 {
		return fmt.Errorf("invalid PORT: must be a positive integer")
	}
	var bad []string
	if len(c.SecretKey) < 32 {
		bad = append(bad, "ITCHI_SECRET_KEY (min 32 chars)")
	}
	if len(c.EncryptionKey) < 32 {
		bad = append(bad, "ITCHI_ENCRYPTION_KEY (min 32 chars)")
	}
	if c.DatabaseURL == "" {
		bad = append(bad, "DATABASE_URL")
	}
	if c.InternalAPIKeyRequired && c.InternalAPIKey == "" {
		bad = append(bad, "INTERNAL_API_KEY")
	}
	if c.NudgeNoCVAfterHours < 1 {
		bad = append(bad, "NUDGE_NO_CV_AFTER_HOURS (min 1)")
	}
	if c.NudgeApplyAfterDays < 1 {
		bad = append(bad, "NUDGE_APPLY_AFTER_DAYS (min 1)")
	}
	if len(bad) > 0 {
		return fmt.Errorf("required environment variables are missing or invalid: %s", strings.Join(bad, ", "))
	}
	return nil
}

func getStringWithDefault(key, defaultValue string) string {
	viper.SetDefault(key, defaultValue)
	return viper.GetString(key)
}

func getIntWithDefault(key string, defaultValue int) int {
	viper.SetDefault(key, defaultValue)
	return viper.GetInt(key)
}

func getBoolWithDefault(key string, defaultValue bool) bool {
	viper.SetDefault(key, defaultValue)
	return viper.GetBool(key)
}
