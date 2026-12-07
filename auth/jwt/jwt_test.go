package jwt

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	jwtlib "github.com/golang-jwt/jwt/v5"
	"github.com/uptrace/bunrouter"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func testConfig() *Config {
	return &Config{
		Algorithm: "HS256",
		Secret:    "test-secret",
		Issuer:    "sicky-test",
		Audience:  []string{"api"},
		TTL:       time.Minute,
	}
}

func TestHMACSignVerify(t *testing.T) {
	cfg := testConfig()

	signer, err := NewSigner(cfg)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}

	verifier, err := NewVerifier(cfg)
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}

	token, err := signer.Sign("alice", []string{"read", "write"}, []string{"admin"}, map[string]any{"tenant": "acme"})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	principal, err := verifier.Verify(context.Background(), token)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}

	if principal.Subject != "alice" || !principal.HasScope("read") || !principal.HasRole("admin") {
		t.Fatalf("principal = %+v", principal)
	}

	if principal.Claims["tenant"] != "acme" {
		t.Fatalf("extra claim = %v", principal.Claims["tenant"])
	}
}

func TestVerifyRejectsWrongSecretIssuerAudience(t *testing.T) {
	cfg := testConfig()

	signer, err := NewSigner(cfg)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}

	token, err := signer.Sign("alice", nil, nil, nil)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	badSecret := testConfig()
	badSecret.Secret = "other"
	badIssuer := testConfig()
	badIssuer.Issuer = "other"
	badAudience := testConfig()
	badAudience.Audience = []string{"other"}

	for name, verifierCfg := range map[string]*Config{
		"secret":   badSecret,
		"issuer":   badIssuer,
		"audience": badAudience,
	} {
		verifier, err := NewVerifier(verifierCfg)
		if err != nil {
			t.Fatalf("%s NewVerifier: %v", name, err)
		}

		if _, err := verifier.Verify(context.Background(), token); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s Verify = %v, want ErrInvalidToken", name, err)
		}
	}
}

func TestVerifyRequiresExpirationByDefault(t *testing.T) {
	cfg := testConfig()

	token, err := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, jwtlib.MapClaims{
		"sub": "alice",
		"iss": cfg.Issuer,
		"aud": cfg.Audience,
	}).SignedString([]byte(cfg.Secret))
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	verifier, err := NewVerifier(cfg)
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}

	if _, err := verifier.Verify(context.Background(), token); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("missing exp Verify = %v, want ErrInvalidToken", err)
	}

	allow := testConfig()
	allow.AllowNoExpiration = true
	verifier, err = NewVerifier(allow)
	if err != nil {
		t.Fatalf("NewVerifier allow: %v", err)
	}

	if _, err := verifier.Verify(context.Background(), token); err != nil {
		t.Fatalf("allowed missing exp Verify: %v", err)
	}
}

func TestVerifyRejectsExpiredAndNoneAlgorithms(t *testing.T) {
	cfg := testConfig()

	expired, err := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, jwtlib.MapClaims{
		"sub": "alice",
		"iss": cfg.Issuer,
		"aud": cfg.Audience,
		"exp": time.Now().Add(-time.Minute).Unix(),
	}).SignedString([]byte(cfg.Secret))
	if err != nil {
		t.Fatalf("sign expired: %v", err)
	}

	verifier, err := NewVerifier(cfg)
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}

	if _, err := verifier.Verify(context.Background(), expired); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expired Verify = %v, want ErrInvalidToken", err)
	}

	none, err := jwtlib.NewWithClaims(jwtlib.SigningMethodNone, jwtlib.MapClaims{
		"sub": "alice",
		"exp": time.Now().Add(time.Minute).Unix(),
	}).SignedString(jwtlib.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("sign none: %v", err)
	}

	if _, err := verifier.Verify(context.Background(), none); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("none Verify = %v, want ErrInvalidToken", err)
	}
}

func TestKeyFunc(t *testing.T) {
	cfg := testConfig()

	signer, err := NewSigner(cfg)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}

	token, err := signer.Sign("alice", nil, nil, nil)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	verifier, err := NewVerifierWithKeyFunc(cfg, func(context.Context, *jwtlib.Token) (any, error) {
		return []byte(cfg.Secret), nil
	})
	if err != nil {
		t.Fatalf("NewVerifierWithKeyFunc: %v", err)
	}

	if _, err := verifier.Verify(context.Background(), token); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestRSASignVerify(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa key: %v", err)
	}

	privDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal private: %v", err)
	}

	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("marshal public: %v", err)
	}

	cfg := &Config{
		Algorithm:     "RS256",
		PrivateKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})),
		PublicKeyPEM:  string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})),
		TTL:           time.Minute,
	}

	signer, err := NewSigner(cfg)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}

	verifier, err := NewVerifier(cfg)
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}

	token, err := signer.Sign("alice", nil, nil, nil)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	if _, err := verifier.Verify(context.Background(), token); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestES256SignVerify(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa key: %v", err)
	}

	privDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal private: %v", err)
	}

	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("marshal public: %v", err)
	}

	cfg := &Config{
		Algorithm:     "ES256",
		PrivateKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})),
		PublicKeyPEM:  string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})),
		TTL:           time.Minute,
	}

	signer, err := NewSigner(cfg)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}

	verifier, err := NewVerifier(cfg)
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}

	token, err := signer.Sign("alice", nil, nil, nil)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	if _, err := verifier.Verify(context.Background(), token); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestHTTPMiddlewareAndScope(t *testing.T) {
	cfg := testConfig()

	signer, err := NewSigner(cfg)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}

	verifier, err := NewVerifier(cfg)
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}

	token, err := signer.Sign("alice", []string{"read"}, nil, nil)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	auth := NewAuthenticator(verifier)
	router := bunrouter.New(
		bunrouter.Use(auth.HTTP),
		bunrouter.Use(RequireScopeHTTP("read")),
	)
	router.GET("/", func(w http.ResponseWriter, _ bunrouter.Request) error {
		_, _ = w.Write([]byte("ok"))

		return nil
	})

	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("valid request = %d %q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", http.NoBody))

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token = %d, want 401", rec.Code)
	}
}

func TestFiberMiddleware(t *testing.T) {
	cfg := testConfig()

	signer, err := NewSigner(cfg)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}

	verifier, err := NewVerifier(cfg)
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}

	token, err := signer.Sign("alice", []string{"read"}, nil, nil)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	auth := NewAuthenticator(verifier)
	app := fiber.New()
	app.Use(auth.Fiber)
	app.Get("/", func(c fiber.Ctx) error {
		return c.SendString("ok")
	})

	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5000})
	if err != nil {
		t.Fatalf("request: %v", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid request = %d, want 200", resp.StatusCode)
	}

	resp, err = app.Test(httptest.NewRequest(http.MethodGet, "/", http.NoBody), fiber.TestConfig{Timeout: 5000})
	if err != nil {
		t.Fatalf("missing request: %v", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing token = %d, want 401", resp.StatusCode)
	}
}

func TestGRPCUnaryMiddleware(t *testing.T) {
	cfg := testConfig()

	signer, err := NewSigner(cfg)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}

	verifier, err := NewVerifier(cfg)
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}

	token, err := signer.Sign("alice", []string{"read"}, nil, nil)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	auth := NewAuthenticator(verifier)
	interceptor := auth.Unary()

	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+token))
	_, err = interceptor(ctx, nil, &grpc.UnaryServerInfo{}, func(ctx context.Context, _ any) (any, error) {
		principal, ok := PrincipalFromContext(ctx)
		if !ok || principal.Subject != "alice" {
			return nil, errors.New("principal missing")
		}

		return "ok", nil
	})
	if err != nil {
		t.Fatalf("interceptor: %v", err)
	}

	_, err = interceptor(context.Background(), nil, &grpc.UnaryServerInfo{}, func(context.Context, any) (any, error) {
		return nil, nil
	})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("missing metadata = %v, want Unauthenticated", err)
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
