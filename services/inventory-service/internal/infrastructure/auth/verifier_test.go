package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const issuer = "http://issuer.test/realms/commerceflow"

func newKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func jwks(t *testing.T, kid string, pub *rsa.PublicKey, up *atomic.Bool) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !up.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes())
		n := base64.RawURLEncoding.EncodeToString(pub.N.Bytes())
		_, _ = fmt.Fprintf(w, `{"keys":[{"kty":"RSA","use":"sig","alg":"RS256","kid":%q,"n":%q,"e":%q}]}`, kid, n, e)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func sign(t *testing.T, method jwt.SigningMethod, key any, change func(jwt.MapClaims)) string {
	t.Helper()
	c := jwt.MapClaims{
		"iss": issuer, "aud": []string{"product-service", Audience}, "sub": "staff",
		"exp": time.Now().Add(5 * time.Minute).Unix(), "realm_access": map[string]any{"roles": []string{"inventory-admin"}},
	}
	if change != nil {
		change(c)
	}
	tok := jwt.NewWithClaims(method, c)
	tok.Header["kid"] = "k1"
	s, err := tok.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestVerifier_Roles(t *testing.T) {
	key := newKey(t)
	var up atomic.Bool
	up.Store(true)
	v, err := NewVerifier(context.Background(), jwks(t, "k1", &key.PublicKey, &up), issuer)
	if err != nil {
		t.Fatal(err)
	}
	roles, err := v.Roles(context.Background(), sign(t, jwt.SigningMethodRS256, key, nil))
	if err != nil || !slices.Equal(roles, []string{"inventory-admin"}) {
		t.Fatalf("valid token: roles=%v err=%v", roles, err)
	}

	der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	set := func(k string, val any) func(jwt.MapClaims) { return func(c jwt.MapClaims) { c[k] = val } }
	bad := map[string]string{
		"empty":                 "",
		"garbage":               "a.b.c",
		"expired":               sign(t, jwt.SigningMethodRS256, key, set("exp", time.Now().Add(-5*time.Minute).Unix())),
		"without expiry":        sign(t, jwt.SigningMethodRS256, key, func(c jwt.MapClaims) { delete(c, "exp") }),
		"other audience":        sign(t, jwt.SigningMethodRS256, key, set("aud", "order-service")),
		"other issuer":          sign(t, jwt.SigningMethodRS256, key, set("iss", "http://evil.test")),
		"other key":             sign(t, jwt.SigningMethodRS256, newKey(t), nil),
		"alg none":              sign(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, nil),
		"HS256 with the public": sign(t, jwt.SigningMethodHS256, der, nil),
	}
	for name, token := range bad {
		if _, err := v.Roles(context.Background(), token); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: err = %v, want ErrInvalidToken", name, err)
		}
	}
}

func TestVerifier_StartsWithoutIdentityProvider(t *testing.T) {
	key := newKey(t)
	var up atomic.Bool // down at startup
	v, err := NewVerifier(context.Background(), jwks(t, "k1", &key.PublicKey, &up), issuer)
	if err != nil {
		t.Fatalf("must start without the identity provider: %v", err)
	}
	token := sign(t, jwt.SigningMethodRS256, key, nil)
	up.Store(true)
	if _, err := v.Roles(context.Background(), token); err != nil {
		t.Fatalf("keys must be fetched for an unknown key id: %v", err)
	}
}

func TestVerifier_FailsClosedWithoutKeys(t *testing.T) {
	key := newKey(t)
	var up atomic.Bool // never up
	v, err := NewVerifier(context.Background(), jwks(t, "k1", &key.PublicKey, &up), issuer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Roles(context.Background(), sign(t, jwt.SigningMethodRS256, key, nil)); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken while the keys cannot be loaded", err)
	}
}
