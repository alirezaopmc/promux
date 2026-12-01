package config

import (
	"errors"
	"os"
	"regexp"
	"strconv"
	"time"
)

const (
	DefaultPollInterval             = 1 * time.Second
	DefaultPrimeInterval            = 60 * time.Second
	DefaultProactiveRefreshInterval = 15 * time.Minute

	DefaultCooldownMinutes          = 60
	DefaultLockTimeout              = 10 * time.Second
	DefaultHTTPTimeout              = 5 * time.Second
	DefaultTokenExpiryBufferSeconds = 60
	DefaultQuotaCacheTTLSeconds     = 300
	UserAgent                       = "antigravity"

	CodeAssistBaseURL         = "https://cloudcode-pa.googleapis.com"
	FallbackCodeAssistBaseURL = "https://daily-cloudcode-pa.googleapis.com"
	LoadEndpoint              = "/v1internal:loadCodeAssist"
	QuotaEndpoint             = "/v1internal:retrieveUserQuotaSummary"
	UserQuotaEndpoint         = "/v1internal:retrieveUserQuota"
)

var (
	// DefaultOAuthClientID and DefaultOAuthClientSecret can be injected at build time
	// via -ldflags "-X github.com/alirezaopmc/promux/pkg/config.DefaultOAuthClientID=...".
	DefaultOAuthClientID     = ""
	DefaultOAuthClientSecret = ""

	// ErrOAuthCredentialsUnset is returned when native OAuth token refresh is invoked
	// without configured OAuth client credentials.
	ErrOAuthCredentialsUnset = errors.New("OAuth client credentials not configured; set PROMUX_OAUTH_CLIENT_ID and PROMUX_OAUTH_CLIENT_SECRET (or build with -ldflags)")

	IndividualQuotaRegex   = regexp.MustCompile(`(?i)Individual quota reached`)
	ResourceExhaustedRegex = regexp.MustCompile(`(?i)RESOURCE_EXHAUSTED\s*\(\s*code\s*429\s*\)|RESOURCE_EXHAUSTED`)
	WeeklyQuotaRegex       = regexp.MustCompile(`(?i)weekly quota reached`)
	ResetHintRegex         = regexp.MustCompile(`(?i)Resets in\s+(?P<reset>~?[^.)\n]+)`)
)

func OAuthTokenURL() string {
	if u := os.Getenv("PROMUX_OAUTH_TOKEN_URL"); u != "" {
		return u
	}
	return "https://oauth2.googleapis.com/token"
}

func OAuthClientID() string {
	if id := os.Getenv("PROMUX_OAUTH_CLIENT_ID"); id != "" {
		return id
	}
	return DefaultOAuthClientID
}

func OAuthClientSecret() string {
	if s := os.Getenv("PROMUX_OAUTH_CLIENT_SECRET"); s != "" {
		return s
	}
	return DefaultOAuthClientSecret
}

// OAuthClientCredentials returns the configured OAuth client ID and secret, or
// ErrOAuthCredentialsUnset if either value is empty.
func OAuthClientCredentials() (string, string, error) {
	id := OAuthClientID()
	secret := OAuthClientSecret()
	if id == "" || secret == "" {
		return "", "", ErrOAuthCredentialsUnset
	}
	return id, secret, nil
}

func GetHTTPTimeout() time.Duration {
	if envVal := os.Getenv("PROMUX_HTTP_TIMEOUT"); envVal != "" {
		if sec, err := strconv.ParseFloat(envVal, 64); err == nil && sec > 0 {
			return time.Duration(sec * float64(time.Second))
		}
	}
	return DefaultHTTPTimeout
}
