package http

import (
	"context"
	"net/http"
	"slices"
	"strings"
)

// TokenVerifier returns the roles of a valid access token and an error for any other token.
type TokenVerifier interface {
	Roles(ctx context.Context, token string) ([]string, error)
}

// requireRole lets a request through only with a valid bearer token that carries the role:
// 401 without a valid token, 403 without the role. Without a verifier nothing gets through.
func requireRole(v TokenVerifier, role string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if v == nil || !strings.EqualFold(scheme, "Bearer") || token == "" {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeProblem(w, http.StatusUnauthorized, "unauthenticated", "Sign-in required")
			return
		}
		roles, err := v.Roles(r.Context(), token)
		if err != nil {
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			writeProblem(w, http.StatusUnauthorized, "unauthenticated", "Sign-in required")
			return
		}
		if !slices.Contains(roles, role) {
			writeProblem(w, http.StatusForbidden, "forbidden", "Not allowed")
			return
		}
		next(w, r)
	}
}

// checkToken is for public operations: no token is needed, but a bearer token that is sent
// must be valid (ADR-0015), so a client never works on with an expired session unnoticed.
func checkToken(v TokenVerifier, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if strings.EqualFold(scheme, "Bearer") {
			valid := v != nil
			if valid {
				_, err := v.Roles(r.Context(), token)
				valid = err == nil
			}
			if !valid {
				w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				writeProblem(w, http.StatusUnauthorized, "unauthenticated", "Sign-in required")
				return
			}
		}
		next(w, r)
	}
}
