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
 * @file config.go
 * @package jwt
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package jwt

import (
	"errors"
	"fmt"
	"strings"
	"time"

	jwtlib "github.com/golang-jwt/jwt/v5"

	"github.com/go-sicky/sicky/utils"
)

const (
	// DefaultAlgorithm is used when Config.Algorithm is empty.
	DefaultAlgorithm = "HS256"
	// DefaultTTL is the access-token lifetime when Config.TTL is zero.
	DefaultTTL = 15 * time.Minute
)

// ErrInvalidToken is the public verification failure. Callers should not
// forward its detail to an untrusted client.
var ErrInvalidToken = errors.New("jwt: invalid token")

// ErrMissingToken reports an empty Authorization value.
var ErrMissingToken = errors.New("jwt: missing bearer token")

// Config describes one JWT issuer/verifier pair. HS* uses Secret; RS*/ES*
// uses the PEM key material. A verifier may use PublicKeyPEM alone; a signer
// requires PrivateKeyPEM. OIDC/JWKS belongs in the application layer via
// NewVerifierWithKeyFunc.
type Config struct {
	Algorithm         string        `json:"algorithm"           mapstructure:"algorithm"           yaml:"algorithm"`
	Secret            string        `json:"secret"              mapstructure:"secret"              yaml:"secret"`
	PrivateKeyPEM     string        `json:"private_key_pem"     mapstructure:"private_key_pem"     yaml:"private_key_pem"`
	PublicKeyPEM      string        `json:"public_key_pem"      mapstructure:"public_key_pem"      yaml:"public_key_pem"`
	Issuer            string        `json:"issuer"              mapstructure:"issuer"              yaml:"issuer"`
	Audience          []string      `json:"audience"            mapstructure:"audience"            yaml:"audience"`
	Leeway            time.Duration `json:"leeway"              mapstructure:"leeway"              yaml:"leeway"`
	TTL               time.Duration `json:"ttl"                 mapstructure:"ttl"                 yaml:"ttl"`
	AllowNoExpiration bool          `json:"allow_no_expiration" mapstructure:"allow_no_expiration" yaml:"allow_no_expiration"`
}

// Ensure fills defaults and returns the receiver (nil-safe).
func (c *Config) Ensure() *Config {
	if c == nil {
		c = &Config{}
	}

	if c.Algorithm == "" {
		c.Algorithm = DefaultAlgorithm
	}

	c.Algorithm = strings.ToUpper(strings.TrimSpace(c.Algorithm))
	c.Leeway = max(utils.NormalizeDuration(c.Leeway), 0)
	c.TTL = utils.NormalizeDuration(c.TTL)

	if c.TTL <= 0 {
		c.TTL = DefaultTTL
	}

	return c
}

// Validate checks that the configured algorithm and static key material agree.
func (c *Config) Validate() error {
	if c == nil {
		return nil
	}

	if err := c.validateAlgorithm(); err != nil {
		return err
	}

	if strings.HasPrefix(c.Algorithm, "HS") && strings.TrimSpace(c.Secret) == "" {
		return errors.New("jwt: HS* requires secret")
	}

	if strings.HasPrefix(c.Algorithm, "RS") || strings.HasPrefix(c.Algorithm, "ES") {
		if strings.TrimSpace(c.PublicKeyPEM) == "" && strings.TrimSpace(c.PrivateKeyPEM) == "" {
			return errors.New("jwt: RS*/ES* requires public_key_pem or private_key_pem")
		}
	}

	return nil
}

func (c *Config) validateAlgorithm() error {
	if !supportedAlgorithm(c.Algorithm) {
		return fmt.Errorf("jwt: unsupported algorithm %q", c.Algorithm)
	}

	return nil
}

func supportedAlgorithm(alg string) bool {
	switch alg {
	case "HS256", "HS384", "HS512",
		"RS256", "RS384", "RS512",
		"ES256", "ES384", "ES512":
		return true
	default:
		return false
	}
}

func (c *Config) signingKey() (any, error) {
	switch {
	case strings.HasPrefix(c.Algorithm, "HS"):
		return []byte(c.Secret), nil
	case strings.HasPrefix(c.Algorithm, "RS"):
		key, err := jwtlib.ParseRSAPrivateKeyFromPEM([]byte(c.PrivateKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("jwt: parse RSA private key: %w", err)
		}

		return key, nil
	case strings.HasPrefix(c.Algorithm, "ES"):
		key, err := jwtlib.ParseECPrivateKeyFromPEM([]byte(c.PrivateKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("jwt: parse EC private key: %w", err)
		}

		return key, nil
	default:
		return nil, fmt.Errorf("jwt: unsupported algorithm %q", c.Algorithm)
	}
}

func (c *Config) verificationKey() (any, error) {
	switch {
	case strings.HasPrefix(c.Algorithm, "HS"):
		return []byte(c.Secret), nil
	case strings.HasPrefix(c.Algorithm, "RS"):
		if c.PublicKeyPEM != "" {
			key, err := jwtlib.ParseRSAPublicKeyFromPEM([]byte(c.PublicKeyPEM))
			if err != nil {
				return nil, fmt.Errorf("jwt: parse RSA public key: %w", err)
			}

			return key, nil
		}

		key, err := jwtlib.ParseRSAPrivateKeyFromPEM([]byte(c.PrivateKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("jwt: parse RSA private key: %w", err)
		}

		return &key.PublicKey, nil
	case strings.HasPrefix(c.Algorithm, "ES"):
		if c.PublicKeyPEM != "" {
			key, err := jwtlib.ParseECPublicKeyFromPEM([]byte(c.PublicKeyPEM))
			if err != nil {
				return nil, fmt.Errorf("jwt: parse EC public key: %w", err)
			}

			return key, nil
		}

		key, err := jwtlib.ParseECPrivateKeyFromPEM([]byte(c.PrivateKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("jwt: parse EC private key: %w", err)
		}

		return &key.PublicKey, nil
	default:
		return nil, fmt.Errorf("jwt: unsupported algorithm %q", c.Algorithm)
	}
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
