// Package appcheck verifies Firebase App Check tokens: proof that a request
// comes from a genuine copy of the mobile app. It says nothing about the user.
package appcheck

import (
	"context"
	"errors"
	"slices"

	"github.com/golang-jwt/jwt/v5"
)

type Verifier struct {
	appIDs []string
	keys   KeySource
	parser *jwt.Parser
}

func NewVerifier(projectNumber string, appIDs []string, keys KeySource) *Verifier {
	return &Verifier{
		appIDs: appIDs,
		keys:   keys,
		parser: jwt.NewParser(
			jwt.WithValidMethods([]string{"RS256"}),
			jwt.WithIssuer("https://firebaseappcheck.googleapis.com/"+projectNumber),
			jwt.WithAudience("projects/"+projectNumber),
			jwt.WithExpirationRequired(),
		),
	}
}

// Verify returns the Firebase app ID the token was issued to.
func (v *Verifier) Verify(ctx context.Context, token string) (string, error) {
	var claims jwt.RegisteredClaims
	_, err := v.parser.ParseWithClaims(token, &claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return v.keys.Key(ctx, kid)
	})
	if err != nil {
		return "", err
	}
	if claims.Subject == "" || !slices.Contains(v.appIDs, claims.Subject) {
		return "", errors.New("App Check token is for an app that is not listed")
	}
	return claims.Subject, nil
}
