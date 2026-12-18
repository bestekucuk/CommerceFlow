// Package auth validates access tokens (JWT) of the identity provider.
package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/MicahParks/jwkset"
	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/time/rate"
)

// Audience is the name this service must have in a token's aud claim.
const Audience = "inventory-service"

// ErrInvalidToken is returned for every token that is not accepted, whatever the reason.
var ErrInvalidToken = errors.New("invalid token")

// Verifier checks signature (RS256, keys from JWKS), issuer, audience and expiry.
type Verifier struct {
	keys   jwt.Keyfunc
	parser *jwt.Parser
}

// NewVerifier starts a JWKS cache that lives until ctx ends. It does not need the identity
// provider at startup: without keys every token is refused, and an unknown key id triggers a
// refresh (rate limited, so made-up key ids cannot flood the provider).
func NewVerifier(ctx context.Context, jwksURL, issuer string) (*Verifier, error) {
	storage, err := jwkset.NewStorageFromHTTP(jwksURL, jwkset.HTTPClientStorageOptions{
		Client:                    &http.Client{Timeout: 3 * time.Second},
		Ctx:                       ctx,
		HTTPTimeout:               3 * time.Second,
		NoErrorReturnFirstHTTPReq: true,
		RefreshInterval:           5 * time.Minute,
		RefreshErrorHandler: func(ctx context.Context, err error) {
			slog.WarnContext(ctx, "jwks refresh failed", "err", err)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("jwks storage: %w", err)
	}
	client, err := jwkset.NewHTTPClient(jwkset.HTTPClientOptions{
		HTTPURLs:          map[string]jwkset.Storage{jwksURL: storage},
		RateLimitWaitMax:  time.Second,
		RefreshUnknownKID: rate.NewLimiter(rate.Every(10*time.Second), 1),
	})
	if err != nil {
		return nil, fmt.Errorf("jwks client: %w", err)
	}
	keys, err := keyfunc.New(keyfunc.Options{Ctx: ctx, Storage: client})
	if err != nil {
		return nil, fmt.Errorf("jwks keyfunc: %w", err)
	}
	return &Verifier{
		keys: keys.Keyfunc,
		parser: jwt.NewParser(
			jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(issuer), jwt.WithAudience(Audience),
			jwt.WithExpirationRequired(), jwt.WithLeeway(30*time.Second),
		),
	}, nil
}

type claims struct {
	jwt.RegisteredClaims
	RealmAccess struct {
		Roles []string `json:"roles"`
	} `json:"realm_access"`
}

// Roles returns the realm roles of a valid token, or ErrInvalidToken.
func (v *Verifier) Roles(ctx context.Context, token string) ([]string, error) {
	var c claims
	if _, err := v.parser.ParseWithClaims(token, &c, v.keys); err != nil {
		slog.DebugContext(ctx, "token refused", "err", err)
		return nil, ErrInvalidToken
	}
	return c.RealmAccess.Roles, nil
}
