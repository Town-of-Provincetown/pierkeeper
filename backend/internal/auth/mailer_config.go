package auth

import (
	"net/http"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
)

// NewMailer preserves provider delivery by default and permits explicit local capture.
func NewMailer(cfg config.Config) (Mailer, error) {
	if err := cfg.ValidateMailCapture(); err != nil {
		return nil, err
	}
	var mailer Mailer = LogMailer{}
	if cfg.EmailCaptureEndpoint != "" {
		// The validated target is a literal loopback address. Never route captures through a proxy.
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		mailer = &PostmarkMailer{
			From: cfg.EmailFrom, Endpoint: cfg.EmailCaptureEndpoint,
			HTTP: &http.Client{
				Transport: transport, Timeout: 10 * time.Second,
				CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
					return http.ErrUseLastResponse
				},
			},
		}
	} else if cfg.PostmarkToken != "" {
		mailer = &PostmarkMailer{Token: cfg.PostmarkToken, From: cfg.EmailFrom}
	}
	return NewAllowlistMailer(mailer, cfg.EmailAllowlist), nil
}
