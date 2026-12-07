# JWT Authentication

`auth/jwt` is a small JWT verifier/signer and transport adapters. It is
JWT-only by design: OIDC discovery, JWKS refresh and an authorization server
belong to the application. A verifier can still consume OIDC keys through
`NewVerifierWithKeyFunc`.

## Verifier

```go
verifier, err := jwt.NewVerifier(&jwt.Config{
    Algorithm: "RS256",
    PublicKeyPEM: publicKeyPEM,
    Issuer:      "https://issuer.example",
    Audience:    []string{"my-api"},
    Leeway:      30 * time.Second,
})
```

- `HS256/384/512` use `Secret`.
- `RS256/384/512` and `ES256/384/512` use `PublicKeyPEM` (or derive it from
  `PrivateKeyPEM`).
- `exp` is required by default; set `AllowNoExpiration: true` only for a
  deliberate legacy token source.
- `WithValidMethods` is always pinned to the configured algorithm, so an
  `alg: none` or algorithm-confusion token is rejected.

For an OIDC/JWKS source, provide the key resolver:

```go
verifier, err := jwt.NewVerifierWithKeyFunc(&jwt.Config{
    Algorithm: "RS256",
    Issuer:    "https://issuer.example",
    Audience:  []string{"my-api"},
}, func(ctx context.Context, token *jwt.Token) (any, error) {
    return applicationKeySet.Key(ctx, token.Header["kid"])
})
```

## Signer

```go
signer, err := jwt.NewSigner(&jwt.Config{
    Algorithm: "HS256",
    Secret:    sessionSecret,
    Issuer:    "my-service",
    Audience:  []string{"my-api"},
    TTL:       15 * time.Minute,
})

token, err := signer.Sign("user-42", []string{"read"}, []string{"admin"}, map[string]any{
    "tenant": "acme",
})
```

## HTTP / Fiber / gRPC

```go
auth := jwt.NewAuthenticator(verifier)

// net/http + bunrouter
srv.Use(auth.HTTP)
srv.Use(jwt.RequireScopeHTTP("read"))

// Fiber
app.Use(auth.Fiber)
app.Use(jwt.RequireScopeFiber("read"))

// gRPC: add auth first, then the scope check
cfg := &srvGRPC.Config{
    UnaryInterceptors: []grpc.UnaryServerInterceptor{
        auth.Unary(),
        jwt.RequireScopeUnary("read"),
    },
    StreamInterceptors: []grpc.StreamServerInterceptor{
        auth.Stream(),
        jwt.RequireScopeStream("read"),
    },
}
```

`PrincipalFromContext` returns the authenticated identity inside a handler.
`Principal.HasScope` / `HasRole` and `RequireScope*` / `RequireRole*` cover the
common checks.

## Security notes

- Do not log the raw token or the verifier error; return `401`/`403` and keep
  the detail server-side.
- `jti` revocation is not built in. Use short TTLs or an application-level
  denylist/store.
- The middleware is transport glue, not an authorization policy engine. Put
  route-level scopes/roles in the application.
