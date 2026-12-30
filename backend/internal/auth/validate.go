package auth

import (
	"errors"
	"strings"
)

var reservedUsernames = map[string]bool{
	"api":              true,
	"login":            true,
	"logout":           true,
	"setup":            true,
	"forgot-password":  true,
	"two-factor-setup": true,
	"admin":            true,
	"settings":         true,
	"new":              true,
	"assets":           true,
	"_server":          true,
	"explore":          true,
	"search":           true,
	"pulls":            true,
	"issues":           true,
	"notifications":    true,
	"stars":            true,
	"users":            true,
	"repos":            true,
	"attachments":      true,
	"static":           true,
	"health":           true,
	"healthz":          true,
	"metrics":          true,
	"git":              true,
}

var reservedRepoNames = map[string]bool{
	"_server": true,
	"api":     true,
	"assets":  true,
	"new":     true,
}

// ValidateUsername checks that s is a valid lowercase username slug.
func ValidateUsername(s string) error {
	if err := validateSlug(s, 39, "username"); err != nil {
		return err
	}
	if strings.HasPrefix(s, ".") || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "_") {
		return errors.New("username must start with a lowercase letter or digit")
	}
	if reservedUsernames[s] {
		return errors.New("username is reserved")
	}
	return nil
}

// ValidateRepoName checks that s is a valid lowercase repository name slug.
func ValidateRepoName(s string) error {
	if err := validateSlug(s, 100, "repository name"); err != nil {
		return err
	}
	if strings.HasPrefix(s, "-") {
		return errors.New("repository name cannot start with '-'")
	}
	if reservedRepoNames[s] {
		return errors.New("repository name is reserved")
	}
	return nil
}

func validateSlug(s string, maxLen int, label string) error {
	if s == "" {
		return errors.New(label + " is required")
	}
	if len(s) > maxLen {
		return errors.New(label + " is too long")
	}
	if s == "." || s == ".." {
		return errors.New(label + " is invalid")
	}
	if strings.Contains(s, "..") {
		return errors.New(label + " cannot contain '..'")
	}
	if strings.HasSuffix(s, ".git") {
		return errors.New(label + " cannot end with '.git'")
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		isPunct := c == '-' || c == '_' || c == '.'
		if !isLower && !isDigit && !isPunct {
			return errors.New(label + " may only contain lowercase letters, digits, '-', '_', and '.'")
		}
	}
	return nil
}
