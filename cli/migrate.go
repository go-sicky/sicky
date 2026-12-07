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
 * @file migrate.go
 * @package cli
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/pflag"

	"github.com/go-sicky/sicky"
	"github.com/go-sicky/sicky/infra"
	migratepkg "github.com/go-sicky/sicky/migrate"
)

// migrateStatusReport is the `sicky migrate status --json` payload. The
// wrapper exists (rather than encoding the slice directly) so the object can
// gain fields without breaking consumers that already parse it.
type migrateStatusReport struct {
	Migrations []migratepkg.Status `json:"migrations"`
}

// statusJSON renders the machine-readable form of status. An empty discovery
// encodes as [] rather than null: a consumer can then range over the field
// without a nil check, and "nothing discovered" stays distinguishable from
// "the tool did not report". Pending entries carry no migrated_at because
// migrate.Status tags that field omitzero.
func statusJSON(statuses []migratepkg.Status) ([]byte, error) {
	if statuses == nil {
		statuses = []migratepkg.Status{}
	}

	return json.MarshalIndent(migrateStatusReport{Migrations: statuses}, "", "  ")
}

func migrateRun(args []string) int {
	fs := pflag.NewFlagSet("migrate", pflag.ContinueOnError)
	configFlag := fs.StringP("config", "C", "config", "Config file base name or path")
	configType := fs.String("config-type", "json", "Config format")
	dir := fs.String("dir", migratepkg.DefaultDir, "Migration directory")
	asGo := fs.Bool("go", false, "Write a Go migration instead of SQL (create only)")
	jsonOut := fs.Bool("json", false, "Emit machine-readable JSON output (status only)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return 0
		}

		fmt.Fprintf(os.Stderr, "sicky migrate: %s\n", err.Error())

		return 1
	}

	rest := fs.Args()
	if len(rest) < 1 {
		fmt.Fprintln(os.Stderr, "sicky migrate: missing subcommand")
		fmt.Fprintln(os.Stderr, "Usage: sicky migrate <up|down|status|create> [name] [flags]")
		fmt.Fprintln(os.Stderr, "  create [name] [--go]  Write a SQL pair, or a Go migration with --go")
		fmt.Fprintln(os.Stderr, "  status [--json]       Print migration state, or the JSON object with --json")

		return 1
	}

	sub := strings.ToLower(rest[0])

	if sub == "create" {
		// --json would have to invent a shape for a subcommand that reports
		// file paths, so it is refused rather than silently ignored.
		if *jsonOut {
			fmt.Fprintln(os.Stderr, "sicky migrate: --json only applies to status")

			return 1
		}

		if len(rest) < 2 {
			fmt.Fprintln(os.Stderr, "sicky migrate create: migration name is required")

			return 1
		}

		if *asGo {
			// A Go migration is a file in the project's own migrations
			// package, so it must be run by the project (go run ./cmd/migrate)
			// rather than by this binary, which cannot import that package.
			file, err := migratepkg.CreateGo(*dir, rest[1])
			if err != nil {
				fmt.Fprintf(os.Stderr, "sicky migrate create: %s\n", err.Error())

				return 1
			}

			fmt.Printf("  created %s\n", file)
			fmt.Println("  run it with: go run ./cmd/migrate up")

			return 0
		}

		files, err := migratepkg.Create(*dir, rest[1])
		if err != nil {
			fmt.Fprintf(os.Stderr, "sicky migrate create: %s\n", err.Error())

			return 1
		}

		for _, file := range files {
			fmt.Printf("  created %s\n", file)
		}

		return 0
	}

	if *asGo {
		fmt.Fprintln(os.Stderr, "sicky migrate: --go only applies to create")

		return 1
	}

	switch sub {
	case "up", "down", "status":
	default:
		fmt.Fprintf(os.Stderr, "sicky migrate: unknown subcommand %q\n", sub)

		return 1
	}

	if *jsonOut && sub != "status" {
		fmt.Fprintln(os.Stderr, "sicky migrate: --json only applies to status")

		return 1
	}

	// sicky.Init parses its own --config/--config-type flags. Hand it a
	// clean argv: the subcommand flags have already been consumed here.
	os.Args = []string{os.Args[0], "--config", *configFlag, "--config-type", *configType}

	ctx := context.Background()
	if err := sicky.Init(&sicky.Options{Context: ctx}); err != nil {
		if errors.Is(err, sicky.ErrVersionShown) || errors.Is(err, sicky.ErrHelpShown) {
			return 0
		}

		fmt.Fprintf(os.Stderr, "sicky migrate: init: %s\n", err.Error())

		return 1
	}

	var cfg struct {
		Sicky *sicky.Config `json:"sicky" mapstructure:"sicky" yaml:"sicky"`
	}

	if err := sicky.ConfigUnmarshal(&cfg); err != nil {
		fmt.Fprintf(os.Stderr, "sicky migrate: config: %s\n", err.Error())

		return 1
	}

	if cfg.Sicky == nil || cfg.Sicky.Infra == nil || cfg.Sicky.Infra.Bun == nil {
		fmt.Fprintln(os.Stderr, "sicky migrate: sicky.infra.bun is not configured")

		return 1
	}

	if _, err := infra.InitBun(cfg.Sicky.Infra.Bun); err != nil {
		fmt.Fprintf(os.Stderr, "sicky migrate: database: %s\n", err.Error())

		return 1
	}

	runner, err := migratepkg.New(infra.GetBun(), *dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sicky migrate: %s\n", err.Error())

		return 1
	}

	switch sub {
	case "up":
		group, err := runner.Up(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "sicky migrate up: %s\n", err.Error())

			return 1
		}

		if group.IsZero() {
			fmt.Println("  no pending migrations")
		} else {
			fmt.Printf("  applied: %s\n", group)
		}
	case "down":
		group, err := runner.Down(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "sicky migrate down: %s\n", err.Error())

			return 1
		}

		if group.IsZero() {
			fmt.Println("  no applied migrations to roll back")
		} else {
			fmt.Printf("  rolled back: %s\n", group)
		}
	case "status":
		statuses, err := runner.Status(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "sicky migrate status: %s\n", err.Error())

			return 1
		}

		if *jsonOut {
			data, err := statusJSON(statuses)
			if err != nil {
				fmt.Fprintf(os.Stderr, "sicky migrate status: %s\n", err.Error())

				return 1
			}

			fmt.Println(string(data))

			return 0
		}

		if len(statuses) == 0 {
			fmt.Println("  no migrations discovered")

			return 0
		}

		for _, status := range statuses {
			label := "pending"
			if status.Applied {
				label = "applied"
			}

			fmt.Printf("  %-8s %s\n", label, status.Name)
		}
	}

	return 0
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
