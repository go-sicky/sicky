/**
 * @file mcp.go
 * @package cli
 * @author Dr.NP <np@herewe.tech>
 * @since 09/06/2026
 */

package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/go-sicky/sicky"
	"github.com/go-sicky/sicky/auth/jwt"
	"github.com/go-sicky/sicky/logger"
	"github.com/go-sicky/sicky/service"
	mcp "github.com/go-sicky/sicky/service/mcp"
	"github.com/go-sicky/sicky/utils"
)

// mcpRun starts the sicky MCP meta-server for AI assistants.
// This is NOT the user business service; use `sicky run` for that.
func mcpRun(cmdName string, args []string) int {
	return serveMCP(cmdName, args)
}

// splitCSV parses a comma-separated flag value. Blanks are dropped so a
// trailing comma and a stray space are harmless.
func splitCSV(raw string) []string {
	var out []string

	for v := range strings.SplitSeq(raw, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}

	return out
}

// splitAllowedHosts parses the comma-separated --allowed-hosts value.
func splitAllowedHosts(raw string) []string {
	return splitCSV(raw)
}

// mcpJWTFlags is the JWT part of the `sicky serve`/`sicky mcp` flag set.
type mcpJWTFlags struct {
	Secret        string
	PublicKeyFile string
	Algorithm     string
	Issuer        string
	Audience      string
}

// configured reports whether any JWT flag was given. A partial set (for
// example only --jwt-issuer) is a configuration error rather than "JWT off":
// the operator asked for JWT and would otherwise get the loopback rules while
// believing the server verifies tokens.
func (f *mcpJWTFlags) configured() bool {
	return f.Secret != "" || f.PublicKeyFile != "" || f.Algorithm != "" || f.Issuer != "" || f.Audience != ""
}

// config validates the flags and builds the verifier configuration. It reads
// the public key file here so an unreadable or unparsable key fails before the
// transport binds.
func (f *mcpJWTFlags) config() (*jwt.Config, error) {
	switch {
	case f.Secret != "" && f.PublicKeyFile != "":
		return nil, errors.New("--jwt-secret and --jwt-public-key-file are mutually exclusive")
	case f.Secret == "" && f.PublicKeyFile == "":
		return nil, errors.New("--jwt-secret or --jwt-public-key-file is required")
	}

	algorithm := strings.ToUpper(strings.TrimSpace(f.Algorithm))
	if algorithm == "" {
		if f.PublicKeyFile != "" {
			// HS* needs a secret, so a key file without an algorithm cannot
			// default to the HS one; guessing RSA vs ECDSA would misreport an
			// EC key as a broken RSA one.
			return nil, errors.New("--jwt-algorithm is required with --jwt-public-key-file (RS* or ES*)")
		}

		algorithm = jwt.DefaultAlgorithm
	}

	cfg := (&jwt.Config{
		Algorithm: algorithm,
		Secret:    f.Secret,
		Issuer:    strings.TrimSpace(f.Issuer),
		Audience:  splitCSV(f.Audience),
	}).Ensure()

	// The key-file checks run on the algorithm family only, so an unknown
	// algorithm falls through to Validate's own "unsupported algorithm" instead
	// of being blamed on a missing key file.
	if f.PublicKeyFile != "" {
		if strings.HasPrefix(algorithm, "HS") {
			return nil, fmt.Errorf("--jwt-algorithm %s does not use --jwt-public-key-file (want RS* or ES*)", algorithm)
		}

		pem, err := os.ReadFile(f.PublicKeyFile)
		if err != nil {
			return nil, fmt.Errorf("--jwt-public-key-file: %w", err)
		}

		cfg.PublicKeyPEM = string(pem)
	} else if strings.HasPrefix(algorithm, "RS") || strings.HasPrefix(algorithm, "ES") {
		return nil, fmt.Errorf("--jwt-algorithm %s requires --jwt-public-key-file", algorithm)
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

// buildMCPGuard turns the parsed flags into the HTTP access guard. A JWT flag
// set replaces the static token: the guard ignores Token whenever an
// Authenticator is present, so `--token` cannot silently widen access next to a
// JWT policy.
func buildMCPGuard(token string, jwtFlags *mcpJWTFlags, allowedHosts []string, listen string) (mcp.HTTPGuardConfig, error) {
	guard := mcp.HTTPGuardConfig{
		Token:        token,
		AllowedHosts: allowedHosts,
		ListenAddr:   listen,
	}

	if !jwtFlags.configured() {
		return guard, nil
	}

	cfg, err := jwtFlags.config()
	if err != nil {
		return mcp.HTTPGuardConfig{}, err
	}

	verifier, err := jwt.NewVerifier(cfg)
	if err != nil {
		return mcp.HTTPGuardConfig{}, err
	}

	guard.Authenticator = jwt.NewAuthenticator(verifier)

	return guard, nil
}

// consumeSubcommandArgs rewrites os.Args to program name plus the
// positional leftovers of a locally parsed flag set, so sicky.Init's
// global parse (ExitOnError) never sees this subcommand's flags.
func consumeSubcommandArgs(fs *pflag.FlagSet) {
	os.Args = append(os.Args[:1], fs.Args()...)
}

// serveMCP holds the shared stdio/http MCP serving logic used by both
// `sicky serve` and `sicky mcp` (kept as an alias for discoverability).
func serveMCP(cmdName string, args []string) int {
	fs := pflag.NewFlagSet(cmdName, pflag.ContinueOnError)
	transport := fs.String("transport", "stdio", "Transport: stdio, http (Streamable HTTP)")
	// Loopback by default: without a token the transport only accepts
	// loopback peers, and a wildcard bind would still be closed to them.
	listen := fs.String("listen", "127.0.0.1:3000", "Streamable HTTP listen address")
	token := fs.String("token", os.Getenv("SICKY_MCP_TOKEN"), "Bearer token for the HTTP transport, ignored when --jwt-secret/--jwt-public-key-file is set (default: SICKY_MCP_TOKEN)")
	allowedHosts := fs.String("allowed-hosts", "", "Extra Host header values accepted without a token (comma separated)")
	jwtSecret := fs.String("jwt-secret", "", "HS256/384/512 secret used to verify bearer JWTs (enables JWT auth)")
	jwtPublicKey := fs.String("jwt-public-key-file", "", "PEM public key file for RS*/ES* JWT verification")
	jwtAlgorithm := fs.String("jwt-algorithm", "", "JWT algorithm: HS256 (default with --jwt-secret) or the RS*/ES* algorithm matching the key file")
	jwtIssuer := fs.String("jwt-issuer", "", "Required JWT issuer (optional)")
	jwtAudience := fs.String("jwt-audience", "", "Required JWT audience, comma separated (optional)")
	name := fs.String("name", "sicky-mcp-server", "MCP server name")
	version := fs.String("version", Version, "MCP server version")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return 0
		}

		fmt.Fprintf(os.Stderr, "sicky %s: %s\n", cmdName, err.Error())

		return 1
	}

	guard, err := buildMCPGuard(*token, &mcpJWTFlags{
		Secret:        *jwtSecret,
		PublicKeyFile: *jwtPublicKey,
		Algorithm:     *jwtAlgorithm,
		Issuer:        *jwtIssuer,
		Audience:      *jwtAudience,
	}, splitAllowedHosts(*allowedHosts), *listen)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sicky %s: %s\n", cmdName, err.Error())

		return 1
	}

	if guard.Authenticator != nil {
		if *token != "" {
			fmt.Fprintln(os.Stderr, "sicky mcp: JWT authentication is configured; --token is ignored")
		}

		if *transport != "http" {
			fmt.Fprintln(os.Stderr, "sicky mcp: JWT guards the HTTP transport only; stdio callers have no principal")
		}
	}

	// sicky.Init re-parses os.Args with the global flag set, which is
	// ExitOnError: leaving these subcommand flags in place made
	// `sicky serve --transport http` die with "unknown flag" (exit 2)
	// before anything was served. They are parsed above - hand Init only
	// what is left.
	consumeSubcommandArgs(fs)

	// MCP stdio owns stdout for JSON-RPC frames. A logger writing JSON to
	// stdout corrupts the protocol stream, so the meta-server always logs
	// to stderr. This also covers the logs emitted by sicky.Init below.
	logger.SetDefaultGeneral(logger.NewGeneral(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := sicky.Init(
		&sicky.Options{
			AppName:   "sicky.mcp",
			Version:   Version,
			Branch:    Branch,
			Commit:    Commit,
			BuildTime: BuildTime,
			Context:   ctx,
			// The meta-server is configured by its own flags, not by a
			// business config file: requiring one made `sicky serve` fail with "Config File not Found" on a fresh checkout.
			DisableConfig: true,
		},
	); err != nil {
		if errors.Is(err, sicky.ErrVersionShown) || errors.Is(err, sicky.ErrHelpShown) {
			return 0
		}

		fmt.Fprintf(os.Stderr, "Init failed: %s\n", err.Error())

		return 1
	}

	svc := mcp.New(
		&service.Options{
			Name:    *name,
			Version: *version,
			Context: ctx,
		},
		&mcp.Config{},
	)

	svc.Handle(newMetaHandler())

	// Canceling ctx is what stops the transport: Run returns on a signal and
	// the serve call below returns on cancellation, so the two always finish
	// together instead of one outliving the process teardown.
	serveErr := make(chan error, 1)

	go func() {
		var err error

		switch *transport {
		case "stdio":
			err = svc.ServeStdio(ctx)

		case "http":
			warnOpenHTTPGuard(*listen, guard.Authenticator != nil || *token != "")
			err = svc.ServeStreamableHTTP(ctx, *listen, mcp.WithHTTPGuard(guard.Guard))

		default:
			err = fmt.Errorf("unknown transport: %s (want stdio or http)", *transport)
		}

		cancel()
		serveErr <- err
	}()

	runErr := sicky.Run(&sicky.Config{
		LogLevel: "info",
	})

	// Run returned on a signal; stop the transport and join its goroutine so
	// a transport error is never mistaken for a clean exit.
	cancel()

	var transportErr error

	select {
	case transportErr = <-serveErr:
	case <-time.After(2 * time.Second):
		// The SDK's stdio transport reads os.Stdin, and closing it does not
		// reliably unblock a read already in progress. The process is exiting,
		// so a transport that will not stop must not hang the teardown.
		fmt.Fprintln(os.Stderr, "sicky mcp: transport did not stop within 2s; exiting")
	}

	if runErr != nil {
		fmt.Fprintf(os.Stderr, "Run failed: %s\n", runErr.Error())

		return 1
	}

	if transportErr != nil && !errors.Is(transportErr, context.Canceled) {
		fmt.Fprintf(os.Stderr, "MCP server error: %s\n", transportErr.Error())

		return 1
	}

	return 0
}

// warnOpenHTTPGuard tells the operator that an external bind without
// authentication will reject every remote client. The transport is not made
// unsafe by it, but the most likely intent was remote access.
func warnOpenHTTPGuard(listen string, authenticated bool) {
	if authenticated || utils.IsLoopbackHost(utils.NormalizeHost(listen)) {
		return
	}

	fmt.Fprintf(os.Stderr, "sicky mcp: listening on %s without authentication; only loopback clients are accepted\n", listen)
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
