package appcheck

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const testApp = "1:123456:android:abc"

type staticKeys map[string]*rsa.PublicKey

func (s staticKeys) Key(_ context.Context, kid string) (*rsa.PublicKey, error) {
	if k, ok := s[kid]; ok {
		return k, nil
	}
	return nil, errors.New("unknown kid")
}

func newKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func validClaims() jwt.MapClaims {
	return jwt.MapClaims{
		"iss": "https://firebaseappcheck.googleapis.com/123456",
		"aud": []string{"projects/123456", "projects/my-app"},
		"sub": testApp,
		"exp": time.Now().Add(time.Hour).Unix(),
	}
}

func sign(t *testing.T, method jwt.SigningMethod, key any, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(method, claims)
	tok.Header["kid"] = "k1"
	s, err := tok.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestVerify(t *testing.T) {
	key, other := newKey(t), newKey(t)
	v := NewVerifier("123456", []string{testApp}, staticKeys{"k1": &key.PublicKey})
	with := func(k string, val any) string {
		c := validClaims()
		if val == nil {
			delete(c, k)
		} else {
			c[k] = val
		}
		return sign(t, jwt.SigningMethodRS256, key, c)
	}
	unknownKid := jwt.NewWithClaims(jwt.SigningMethodRS256, validClaims())
	unknownKid.Header["kid"] = "k9"
	unknownKidToken, _ := unknownKid.SignedString(key)

	cases := []struct {
		name, token string
		ok          bool
	}{
		{"valid", sign(t, jwt.SigningMethodRS256, key, validClaims()), true},
		{"expired", with("exp", time.Now().Add(-time.Hour).Unix()), false},
		{"no expiry", with("exp", nil), false},
		{"issuer of another project", with("iss", "https://firebaseappcheck.googleapis.com/999"), false},
		{"audience of another project", with("aud", []string{"projects/999"}), false},
		{"unlisted app", with("sub", "1:123456:android:other"), false},
		{"no app", with("sub", nil), false},
		{"signed by another key", sign(t, jwt.SigningMethodRS256, other, validClaims()), false},
		{"unknown kid", unknownKidToken, false},
		{"HS256", sign(t, jwt.SigningMethodHS256, []byte("secret"), validClaims()), false},
		{"none", sign(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, validClaims()), false},
		{"empty", "", false},
		{"garbage", "a.b.c", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, err := v.Verify(context.Background(), tc.token)
			if tc.ok && (err != nil || app != testApp) {
				t.Fatalf("got %q, %v", app, err)
			}
			if !tc.ok && (err == nil || app != "") {
				t.Fatalf("accepted a bad token: %q", app)
			}
		})
	}
}
