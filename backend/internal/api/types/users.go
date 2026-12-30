package types

import "gitly/internal/store"

// UserDashboardResponse is the signed-in user's dashboard data.
type UserDashboardResponse struct {
	Repos        []store.Repo        `json:"repos"`
	Starred      []store.Repo        `json:"starred"`
	RecentIssues []store.Issue       `json:"recent_issues"`
	RecentPRs    []store.PullRequest `json:"recent_prs"`
}

// SSHKeysResponse lists the user's SSH keys.
type SSHKeysResponse struct {
	Keys []store.SSHKey `json:"keys"`
}

// SSHKeyResponse wraps a newly added SSH key.
type SSHKeyResponse struct {
	Key *store.SSHKey `json:"key"`
}

// TokensResponse lists the user's personal access tokens.
type TokensResponse struct {
	Tokens []store.PersonalAccessToken `json:"tokens"`
}

// TokenCreatedResponse returns a new token and its plaintext, shown only once.
type TokenCreatedResponse struct {
	Token          *store.PersonalAccessToken `json:"token"`
	PlaintextToken string                     `json:"plaintext_token"`
}

// UserProfileResponse is the data for a user's profile page.
type UserProfileResponse struct {
	User                 *store.User  `json:"user"`
	Repos                []store.Repo `json:"repos"`
	PinnedRepos          []store.Repo `json:"pinned_repos"`
	Readme               string       `json:"readme"`
	ReadmeMentionedUsers []string     `json:"readme_mentioned_users"`
}

// PinnedReposResponse lists a user's pinned repositories.
type PinnedReposResponse struct {
	PinnedRepos []store.Repo `json:"pinned_repos"`
}

// ProfileReadmeResponse returns the saved profile README and the users it mentions.
type ProfileReadmeResponse struct {
	Readme         string   `json:"readme"`
	MentionedUsers []string `json:"mentioned_users"`
}

// AuthSetupClaimResponse is the account detail and ticket for an invite or reset link.
type AuthSetupClaimResponse struct {
	Kind        string `json:"kind"`
	Username    string `json:"username"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Ticket      string `json:"ticket"`
	ExpiresAt   string `json:"expires_at"`
}

// ForgotPasswordResponse is the same reply for every account, known or not.
type ForgotPasswordResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// TwoFactorChallengeReply asks the client for a second factor.
// EmailSent is present only when the server tried to email a code.
type TwoFactorChallengeReply struct {
	TwoFactorRequired bool     `json:"two_factor_required"`
	Challenge         string   `json:"challenge"`
	Methods           []string `json:"methods"`
	ExpiresAt         string   `json:"expires_at"`
	EmailSent         *bool    `json:"email_sent,omitempty"`
}

// TwoFactorChallengeResponse returns a fresh challenge token.
type TwoFactorChallengeResponse struct {
	Challenge string `json:"challenge"`
}

// TwoFactorStatus describes the user's two-factor settings. EmailEnabled is
// true for an admin whose email codes are on by rule. Required means the user
// may not turn the last method off. SetupRequired means the user must set up
// an authenticator app, because email codes are not available either.
type TwoFactorStatus struct {
	TOTPEnabled       bool `json:"totp_enabled"`
	EmailEnabled      bool `json:"email_enabled"`
	RecoveryCodesLeft int  `json:"recovery_codes_left"`
	TOTPAvailable     bool `json:"totp_available"`
	EmailAvailable    bool `json:"email_available"`
	Required          bool `json:"required"`
	SetupRequired     bool `json:"setup_required"`
}

// TOTPSetup is a pending authenticator secret with its QR code as a PNG data URI.
type TOTPSetup struct {
	Secret string `json:"secret"`
	URI    string `json:"uri"`
	QRCode string `json:"qr_code"`
}

// RecoveryCodesResponse returns new recovery codes, shown only once.
type RecoveryCodesResponse struct {
	RecoveryCodes []string `json:"recovery_codes"`
}

// AdminConfirmResponse says until when, in RFC 3339, the session may change
// users.
type AdminConfirmResponse struct {
	ConfirmedUntil string `json:"confirmed_until"`
}

// AdminCreateUserResponse returns the invited user.
// SetupURL is present only when the invite email could not be sent.
type AdminCreateUserResponse struct {
	User      *store.User `json:"user"`
	EmailSent bool        `json:"email_sent"`
	SetupURL  string      `json:"setup_url,omitempty"`
}

// AdminResetUserResponse reports a password reset link.
// SetupURL is present only when the email could not be sent.
type AdminResetUserResponse struct {
	OK        bool   `json:"ok"`
	EmailSent bool   `json:"email_sent"`
	SetupURL  string `json:"setup_url,omitempty"`
}
