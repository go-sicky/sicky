/*
 * The MIT License (MIT)
 *
 * Copyright (c) 2024 HereweTech Co.LTD
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of
 * this software and associated documentation files (the "Software"), to deal in
 * the Software without restriction, including without limitation the rights to
 * use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of
 * the Software, and to permit persons to whom the Software is furnished to do so,
 * subject to the following conditions:
 *
 * The above copyright notice and this permission notice shall be included in all
 * copies or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
 * IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS
 * FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR
 * COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER
 * IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN
 * CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
 */

/**
 * @file jwt.go
 * @package jwt
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package jwt

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	jwtlib "github.com/golang-jwt/jwt/v5"

	"github.com/go-sicky/sicky/utils"
)

// KeyFunc resolves the verification key for a token. It is the application's
// seam for OIDC/JWKS or KMS-backed keys; the framework does not perform
// discovery itself.
type KeyFunc func(context.Context, *jwtlib.Token) (any, error)

// Verifier validates access tokens.
type Verifier struct {
	config  *Config
	parser  *jwtlib.Parser
	key     any
	keyFunc KeyFunc
}

// NewVerifier builds a verifier from static key material.
func NewVerifier(cfg *Config) (*Verifier, error) {
	cfg = cfg.Ensure()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	key, err := cfg.verificationKey()
	if err != nil {
		return nil, err
	}

	return newVerifier(cfg, key, nil), nil
}

// NewVerifierWithKeyFunc builds a verifier whose key is resolved per token.
// Config still controls the algorithm allow list, issuer, audience and
// expiration requirement.
func NewVerifierWithKeyFunc(cfg *Config, keyFunc KeyFunc) (*Verifier, error) {
	cfg = cfg.Ensure()
	if err := cfg.validateAlgorithm(); err != nil {
		return nil, err
	}

	if keyFunc == nil {
		return nil, errors.New("jwt: nil key func")
	}

	return newVerifier(cfg, nil, keyFunc), nil
}

func newVerifier(cfg *Config, key any, keyFunc KeyFunc) *Verifier {
	options := []jwtlib.ParserOption{
		jwtlib.WithValidMethods([]string{cfg.Algorithm}),
	}

	if cfg.Leeway > 0 {
		options = append(options, jwtlib.WithLeeway(cfg.Leeway))
	}

	if cfg.Issuer != "" {
		options = append(options, jwtlib.WithIssuer(cfg.Issuer))
	}

	if len(cfg.Audience) > 0 {
		options = append(options, jwtlib.WithAudience(cfg.Audience...))
	}

	if !cfg.AllowNoExpiration {
		options = append(options, jwtlib.WithExpirationRequired())
	}

	return &Verifier{
		config:  cfg,
		parser:  jwtlib.NewParser(options...),
		key:     key,
		keyFunc: keyFunc,
	}
}

// Verify parses and validates token, returning the principal.
func (v *Verifier) Verify(ctx context.Context, token string) (*Principal, error) {
	if v == nil || v.parser == nil {
		return nil, ErrInvalidToken
	}

	claims := jwtlib.MapClaims{}
	parsed, err := v.parser.ParseWithClaims(token, claims, func(t *jwtlib.Token) (any, error) {
		if v.keyFunc != nil {
			return v.keyFunc(ctx, t)
		}

		return v.key, nil
	})
	if err != nil || !parsed.Valid {
		if err == nil {
			err = errors.New("token is not valid")
		}

		return nil, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}

	return principalFromClaims(claims), nil
}

// Signer issues access tokens.
type Signer struct {
	config *Config
	method jwtlib.SigningMethod
	key    any
}

// NewSigner builds a signer from Config. RS*/ES* require PrivateKeyPEM.
func NewSigner(cfg *Config) (*Signer, error) {
	cfg = cfg.Ensure()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	if strings.HasPrefix(cfg.Algorithm, "RS") || strings.HasPrefix(cfg.Algorithm, "ES") {
		if cfg.PrivateKeyPEM == "" {
			return nil, errors.New("jwt: signer requires private_key_pem")
		}
	}

	method := jwtlib.GetSigningMethod(cfg.Algorithm)
	if method == nil {
		return nil, fmt.Errorf("jwt: unsupported algorithm %q", cfg.Algorithm)
	}

	key, err := cfg.signingKey()
	if err != nil {
		return nil, err
	}

	return &Signer{config: cfg, method: method, key: key}, nil
}

// Sign creates a token for subject at the current time.
func (s *Signer) Sign(subject string, scopes, roles []string, extra map[string]any) (string, error) {
	return s.SignAt(time.Now(), subject, scopes, roles, extra)
}

// SignAt creates a token with explicit issued/not-before/expiry times. It is
// useful for tests and for importing a token issued by another clock.
func (s *Signer) SignAt(now time.Time, subject string, scopes, roles []string, extra map[string]any) (string, error) {
	if s == nil || s.method == nil {
		return "", errors.New("jwt: signer is not initialized")
	}
	claims := jwtlib.MapClaims{
		"sub": subject,
		"iat": now.Unix(),
		"nbf": now.Unix(),
		"exp": now.Add(s.config.TTL).Unix(),
		"jti": utils.RandomString(16),
	}

	if s.config.Issuer != "" {
		claims["iss"] = s.config.Issuer
	}

	if len(s.config.Audience) > 0 {
		claims["aud"] = s.config.Audience
	}

	if len(scopes) > 0 {
		claims["scope"] = joinScopes(scopes)
	}

	if len(roles) > 0 {
		claims["roles"] = roles
	}

	for key, value := range extra {
		if _, reserved := claims[key]; !reserved {
			claims[key] = value
		}
	}

	return jwtlib.NewWithClaims(s.method, claims).SignedString(s.key)
}

func joinScopes(scopes []string) string {
	out := ""

	for _, scope := range scopes {
		if scope == "" {
			continue
		}

		if out != "" {
			out += " "
		}

		out += scope
	}

	return out
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
