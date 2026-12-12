package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"unicode"

	"github.com/google/uuid"
)

// TestLogin uses provider-injected deployment identity, independently pinned by an operator.
// Environment controls cookie security; it does not authorize test login.
type TestLogin struct {
	PlatformHost          string
	Enabled               bool
	Branch                string
	EnvironmentID         string
	ApprovedEnvironmentID string
	EnvironmentName       string
	ReviewerKeySHA256     string
}

func loadTestLogin() TestLogin {
	return TestLogin{
		PlatformHost:          env("PLATFORM_HOST", "harbor.app"),
		Enabled:               os.Getenv("TEST_LOGIN_ENABLED") == "true",
		Branch:                os.Getenv("RAILWAY_GIT_BRANCH"),
		EnvironmentID:         os.Getenv("RAILWAY_ENVIRONMENT_ID"),
		ApprovedEnvironmentID: os.Getenv("TEST_LOGIN_ENVIRONMENT_ID"),
		EnvironmentName:       os.Getenv("RAILWAY_ENVIRONMENT_NAME"),
		ReviewerKeySHA256:     os.Getenv("TEST_LOGIN_REVIEWER_KEY_SHA256"),
	}
}

// Validate fails startup when an enabled picker lacks independent deployment evidence.
func (p TestLogin) Validate() error {
	if !p.Enabled {
		return nil
	}
	bad := func() error {
		return errors.New("test login requires a known non-release branch, an approved nonproduction Railway environment, and a reviewer key hash")
	}
	branch := strings.TrimPrefix(p.Branch, "refs/heads/")
	if !validTestLoginBranch(branch) {
		return bad()
	}

	switch strings.ToLower(branch) {
	case "main", "master", "head", "unknown", "null", "undefined":
		return bad()
	}
	name := strings.ToLower(p.EnvironmentName)
	if name == "" || name == "master" || name != strings.TrimSpace(name) {
		return bad()
	}
	for _, part := range strings.FieldsFunc(name, func(r rune) bool { return r == '-' || r == '_' || r == ' ' || r == '/' }) {
		switch part {
		case "prod", "production", "unknown", "null", "undefined":
			return bad()
		}
	}
	if id, err := uuid.Parse(p.EnvironmentID); err != nil || id == uuid.Nil {
		return bad()
	}
	if p.PlatformHost == "" {
		return bad()
	}
	if p.EnvironmentID == "" || p.EnvironmentID != p.ApprovedEnvironmentID {
		return bad()
	}
	key, err := hex.DecodeString(p.ReviewerKeySHA256)
	if err != nil || len(key) != sha256.Size {
		return bad()
	}
	return nil
}

func (p TestLogin) Available() bool { return p.Enabled && p.Validate() == nil }

// Grant changes when the key or deployment changes, revoking earlier test sessions.
func (p TestLogin) Grant() string {
	if !p.Available() {
		return ""
	}
	sum := sha256.Sum256([]byte(p.Branch + "\x00" + p.EnvironmentID + "\x00" + p.EnvironmentName + "\x00" + p.PlatformHost + "\x00" + p.ReviewerKeySHA256))
	return hex.EncodeToString(sum[:])
}

func validTestLoginBranch(branch string) bool {
	if branch == "" || branch == "@" || strings.HasPrefix(branch, "-") || strings.HasSuffix(branch, ".") {
		return false
	}
	if strings.ContainsAny(branch, " ~^:?*[\\") || strings.Contains(branch, "..") || strings.Contains(branch, "@{") {
		return false
	}
	if strings.IndexFunc(branch, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return false
	}
	for _, part := range strings.Split(branch, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}
