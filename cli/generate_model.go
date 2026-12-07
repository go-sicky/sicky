/**
 * @file generate_model.go
 * @package cli
 * @author Dr.NP <np@herewe.tech>
 * @since 10/19/2026
 */

package cli

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/spf13/pflag"
)

// generateModel adds one bun resource to an existing standard project: the
// model, its service and its HTTP handler, the request/response DTO
// declarations, and — unless --no-wire — the config and main.go wiring.
//
// Every check runs before the first file is written. A project that does not
// carry the standard HTTP layering, a main.go the wiring cannot understand, or
// an existing resource file without --force all fail without leaving a partial
// model behind.
func generateModel(args []string) int {
	fs := pflag.NewFlagSet("generate model", pflag.ContinueOnError)
	output := fs.StringP("output", "o", "", "Project directory (default: current directory)")
	force := fs.Bool("force", false, "Overwrite existing model files")
	noWire := fs.Bool("no-wire", false, "Write files only; do not edit config.json or main.go")
	dialectFlag := fs.String("dialect", "postgres", "SQL dialect of the generated migration: postgres, mysql, sqlite, mssql, dameng")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(os.Stderr, "sicky generate model: %s\n", err.Error())

		return 1
	}

	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "sicky generate model: missing model name")
		fmt.Fprintln(os.Stderr, "Usage: sicky generate model <name> [--output <dir>] [--force] [--no-wire] [--dialect <name>]")

		return 1
	}

	if fs.NArg() > 1 {
		fmt.Fprintf(os.Stderr, "sicky generate model: unexpected argument %q\n", fs.Arg(1))

		return 1
	}

	// The dialect is checked before the first stat or mkdir: an unsupported
	// value must leave the project untouched rather than fail halfway through.
	dialect, err := normalizeDialect(*dialectFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sicky generate model: %s\n", err.Error())

		return 1
	}

	// The shared validator owns the reserved names (auth, http), the
	// identifier grammar and the table-name collisions, so generate model
	// accepts exactly the names `sicky new --model` accepts.
	specs, err := modelSpecs([]string{fs.Arg(0)})
	if err != nil {
		fmt.Fprintf(os.Stderr, "sicky generate model: %s\n", err.Error())

		return 1
	}

	if len(specs) != 1 {
		fmt.Fprintln(os.Stderr, "sicky generate model: missing model name")

		return 1
	}

	spec := specs[0]

	dir := *output
	if dir == "" {
		dir = "."
	}

	// The output root is checked before any stat or mkdir, so "-o ../x"
	// cannot create directories the path guard would later reject.
	if err := validateOutputRoot(*output); err != nil {
		fmt.Fprintf(os.Stderr, "sicky generate model: %s\n", err.Error())

		return 1
	}

	module, err := preflightModelProject(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sicky generate model: %s\n", err.Error())

		return 1
	}

	resources := modelResourceFiles(dir, spec)

	// modelSpecs only sees the names on this command line. A later
	// invocation with another spelling of an existing model (my-key, then
	// my_key) would write a second declaration of MyKey and a second model
	// mapped to table my_key, which cannot compile. The file-exists check
	// below cannot see it because the destination paths differ.
	conflict, err := findModelConflict(dir, spec)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sicky generate model: %s\n", err.Error())

		return 1
	}

	if conflict != "" {
		fmt.Fprintf(
			os.Stderr,
			"sicky generate model: model %q collides with %s: both resolve to type %s and table %q\n",
			spec.Name, conflict, spec.ExportedName, spec.Table,
		)

		return 1
	}

	// A repeat without --force is all-or-nothing: report the first occupied
	// path and return before anything is written or wired. A stat that fails
	// for any reason other than "absent" must not be read as "safe to write".
	if !*force {
		for _, resource := range resources {
			_, statErr := os.Stat(resource.path)

			switch {
			case statErr == nil:
				fmt.Fprintf(os.Stderr, "sicky generate model: %s exists (use --force)\n", resource.path)

				return 1
			case !errors.Is(statErr, os.ErrNotExist):
				fmt.Fprintf(os.Stderr, "sicky generate model: %s: %s\n", resource.path, statErr.Error())

				return 1
			}
		}
	}

	// Identity is resolved once, from the target project rather than the
	// process working directory, so --output files describe the project they
	// land in.
	gc := &generateContext{
		Name:                spec.Name,
		ExportedName:        spec.ExportedName,
		Module:              module,
		Table:               spec.Table,
		Dialect:             dialect,
		WithAuth:            handlerHasValidateSession(filepath.Join(dir, "handler", "http.go")),
		dialectTemplateData: dialectTemplate(dialect, spec.Table),
		Root:                dir,
	}
	fillGenerateIdentity(gc)

	// Plan everything before the first write. A rejected template, DTO file,
	// config.json or main.go exits 1 with the tree untouched.
	contents := make([]string, len(resources))

	for i, resource := range resources {
		data := *gc
		data.Brief = resource.brief

		content, renderErr := renderGenerateContent(resource.template, resource.path, &data)
		if renderErr != nil {
			fmt.Fprintf(os.Stderr, "sicky generate model: %s\n", renderErr.Error())

			return 1
		}

		contents[i] = content
	}

	requestDecls, responseDecls, err := renderModelDeclarations(gc)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sicky generate model: %s\n", err.Error())

		return 1
	}

	requestPath := filepath.Join(dir, "handler", "request", "http.go")
	responsePath := filepath.Join(dir, "handler", "response", "http.go")

	requestOut, err := planAppendDecls(requestPath, requestDecls)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sicky generate model: %s\n", err.Error())

		return 1
	}

	responseOut, err := planAppendDecls(responsePath, responseDecls)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sicky generate model: %s\n", err.Error())

		return 1
	}

	configPath := filepath.Join(dir, "config.json")
	mainPath := filepath.Join(dir, "main.go")

	var configOut, mainOut []byte

	if !*noWire {
		configOut, err = planWireConfigBun(configPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "sicky generate model: %s\n", err.Error())

			return 1
		}

		mainOut, err = planWireMainGo(mainPath, module, spec.Name, spec.ExportedName)
		if err != nil {
			fmt.Fprintf(os.Stderr, "sicky generate model: %s\n", err.Error())

			return 1
		}
	}

	// Apply. Every expected failure was caught above; what remains is I/O.
	for _, sub := range []string{"model", "service", "migrations"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "sicky generate model: %s\n", err.Error())

			return 1
		}
	}

	for i, resource := range resources {
		if err := writeAtomic(resource.path, []byte(contents[i])); err != nil {
			fmt.Fprintf(os.Stderr, "sicky generate model: create %s: %s\n", resource.path, err.Error())

			return 1
		}

		fmt.Printf("  \u2714 Created %s\n", resource.path)
	}

	for _, dto := range []struct {
		path string
		out  []byte
	}{
		{requestPath, requestOut},
		{responsePath, responseOut},
	} {
		if len(dto.out) > 0 {
			if err := writeAtomic(dto.path, dto.out); err != nil {
				fmt.Fprintf(os.Stderr, "sicky generate model: write %s: %s\n", dto.path, err.Error())

				return 1
			}
		}

		fmt.Printf("  \u2714 Ensured declarations in %s\n", dto.path)
	}

	if *noWire {
		printModelManualWiring(spec)

		return 0
	}

	if len(configOut) > 0 {
		if err := writeAtomic(configPath, configOut); err != nil {
			fmt.Fprintf(os.Stderr, "sicky generate model: write %s: %s\n", configPath, err.Error())

			return 1
		}
	}

	fmt.Printf("  \u2714 Wired %s\n", configPath)

	if len(mainOut) > 0 {
		if err := writeAtomic(mainPath, mainOut); err != nil {
			fmt.Fprintf(os.Stderr, "sicky generate model: write %s: %s\n", mainPath, err.Error())

			return 1
		}
	}

	fmt.Printf("  \u2714 Wired %s\n", mainPath)

	return 0
}

// modelResource is one full file generate model owns.
type modelResource struct {
	path     string
	template string
	brief    string
}

// dialectNames lists the SQL dialects the entity migration templates render.
// It is the single source for --dialect validation and the error message.
var dialectNames = []string{"postgres", "mysql", "sqlite", "mssql", "dameng"}

// normalizeDialect validates a --dialect value. An empty value keeps the
// scaffold's default (postgres); anything outside dialectNames is rejected,
// because the templates have no fallback branch and would otherwise render a
// migration for the wrong database.
func normalizeDialect(value string) (string, error) {
	dialect := strings.ToLower(strings.TrimSpace(value))
	if dialect == "" {
		return "postgres", nil
	}

	if slices.Contains(dialectNames, dialect) {
		return dialect, nil
	}

	return "", fmt.Errorf("unknown dialect %q (valid: %s)", value, strings.Join(dialectNames, ", "))
}

// modelResourceFiles names the three per-resource files in the order the
// command reports them.
func modelResourceFiles(dir string, spec modelSpec) []modelResource {
	migrationName := time.Now().Format("20060102150405") + "_" + spec.Table

	return []modelResource{
		{
			path:     filepath.Join(dir, "model", spec.Name+".go"),
			template: "template/entity/model.go.gotmpl",
			brief:    "This file defines the " + spec.ExportedName + " bun model.",
		},
		{
			path:     filepath.Join(dir, "service", spec.Name+".go"),
			template: "template/entity/service.go.gotmpl",
			brief:    "This file defines the " + spec.ExportedName + " service.",
		},
		{
			path:     filepath.Join(dir, "handler", spec.Name+".http.go"),
			template: "template/entity/handler.http.go.gotmpl",
			brief:    "This file defines the HTTP handlers for the " + spec.Name + " resource.",
		},
		{
			path:     filepath.Join(dir, "migrations", migrationName+".up.sql"),
			template: "template/entity/migration.up.sql.gotmpl",
		},
		{
			path:     filepath.Join(dir, "migrations", migrationName+".down.sql"),
			template: "template/entity/migration.down.sql.gotmpl",
		},
	}
}

// findModelConflict reports the existing model file in dir that already
// declares spec's Go type or table, if any. modelSpecs only compares the
// names of one invocation, so `generate model my-key` followed by
// `generate model my_key` passed every check and produced a package that
// could not compile: two MyKey declarations, both mapped to table my_key.
//
// The target file itself is not a conflict — --force exists to overwrite
// exactly that path — so only the other spellings are considered.
func findModelConflict(dir string, spec modelSpec) (string, error) {
	modelDir := filepath.Join(dir, "model")

	entries, err := os.ReadDir(modelDir)
	if err != nil {
		// A project without model/ has nothing to collide with; every other
		// read failure makes the existing declarations unknowable, so it must
		// not be treated as "safe to write".
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}

		return "", fmt.Errorf("read model directory: %w", err)
	}

	target := spec.Name + ".go"

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == target {
			continue
		}

		stem := strings.TrimSuffix(name, ".go")
		if tableName(stem) == spec.Table || exportName(stem) == spec.ExportedName {
			return filepath.ToSlash(filepath.Join("model", name)), nil
		}

		types, tables, readErr := readModelIdentities(filepath.Join(modelDir, name))
		if readErr != nil {
			return "", readErr
		}

		if types[spec.ExportedName] || tables[spec.Table] {
			return filepath.ToSlash(filepath.Join("model", name)), nil
		}
	}

	return "", nil
}

// readModelIdentities returns the top-level type names and bun table names an
// existing model file declares. A file may have been renamed without renaming
// the type or the table it maps, so its stem alone cannot answer the question
// findModelConflict asks.
func readModelIdentities(path string) (types, tables map[string]bool, err error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("parse %s: %w", filepath.ToSlash(path), err)
	}

	types = make(map[string]bool)
	tables = make(map[string]bool)

	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}

		for _, typeSpec := range gen.Specs {
			ts, ok := typeSpec.(*ast.TypeSpec)
			if !ok {
				continue
			}

			types[ts.Name.Name] = true

			st, ok := ts.Type.(*ast.StructType)
			if !ok || st.Fields == nil {
				continue
			}

			for _, field := range st.Fields.List {
				if field.Tag == nil {
					continue
				}

				tag, unquoteErr := strconv.Unquote(field.Tag.Value)
				if unquoteErr != nil {
					continue
				}

				for part := range strings.SplitSeq(reflect.StructTag(tag).Get("bun"), ",") {
					if table, found := strings.CutPrefix(part, "table:"); found {
						tables[table] = true
					}
				}
			}
		}
	}

	return types, tables, nil
}

// preflightModelProject checks everything the command needs before it writes:
// the module path, the standard HTTP layering, and a main.go with the anchors
// wireMainGo edits. The returned module path is what the generated imports use.
func preflightModelProject(dir string) (string, error) {
	module, err := moduleFromGoMod(filepath.Join(dir, "go.mod"))
	if err != nil {
		return "", err
	}

	missing := make([]string, 0, 3)

	for _, name := range []string{
		filepath.Join("handler", "http.go"),
		filepath.Join("handler", "request", "http.go"),
		filepath.Join("handler", "response", "http.go"),
	} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			missing = append(missing, filepath.ToSlash(name))
		}
	}

	if len(missing) > 0 {
		return "", fmt.Errorf(
			"missing %s; generate model needs the standard HTTP layering (create the files, or scaffold with `sicky new --http`)",
			strings.Join(missing, ", "),
		)
	}

	if err := checkGenerateMainGo(filepath.Join(dir, "main.go")); err != nil {
		return "", err
	}

	return module, nil
}

// moduleFromGoMod reads the module directive of the project being extended.
// detectModule reads the process working directory, which is not necessarily
// the directory --output names.
func moduleFromGoMod(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read go.mod: %w", err)
	}

	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "module" {
			return fields[1], nil
		}
	}

	return "", errors.New("go.mod has no module directive")
}

// checkGenerateMainGo parses main.go and verifies the anchors wireMainGo needs.
// It is the preflight half of wireMainGo: the same messages, but no edits and
// no write, so a rejected run cannot leave a half-wired project behind.
func checkGenerateMainGo(path string) error {
	src, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read main.go: %w", err)
	}

	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return fmt.Errorf("main.go does not look like a sicky scaffold: %w", err)
	}

	mainFn := funcDeclaration(file, "main")
	if mainFn == nil || mainFn.Body == nil {
		return errors.New("main.go does not look like a sicky scaffold: func main")
	}

	initCall := findInitCall(mainFn)
	if initCall == nil {
		return errors.New("main.go does not look like a sicky scaffold: sicky.Init")
	}

	if optionsComposite(initCall) == nil {
		return errors.New("main.go does not look like a sicky scaffold: sicky.Options")
	}

	return nil
}

// renderModelDeclarations renders the request and response fragments for one
// resource. They are declarations only: no package clause, no imports, and no
// header, because appendDecls merges them into the aggregated DTO files.
func renderModelDeclarations(data *generateContext) (request, response string, err error) {
	request, err = renderEntityFragment("template/entity/request.decls.go.gotmpl", data)
	if err != nil {
		return "", "", err
	}

	response, err = renderEntityFragment("template/entity/response.decls.go.gotmpl", data)
	if err != nil {
		return "", "", err
	}

	return request, response, nil
}

// renderEntityFragment renders a template without the header/footer/format
// pipeline. The fragment is not a file yet; the target file's format pass runs
// after appendDecls merges it.
func renderEntityFragment(name string, data any) (string, error) {
	raw, err := generateTemplates.ReadFile(name)
	if err != nil {
		return "", fmt.Errorf("template %q: %w", name, err)
	}

	tmpl, err := template.New(filepath.Base(name)).Parse(string(raw))
	if err != nil {
		return "", fmt.Errorf("template %q parse: %w", name, err)
	}

	var buf strings.Builder
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("render %s: %w", name, err)
	}

	return buf.String(), nil
}

// printModelManualWiring lists the three places --no-wire leaves untouched.
func printModelManualWiring(spec modelSpec) {
	fmt.Println()
	fmt.Println("  Manual wiring required (--no-wire):")
	fmt.Println("    1. config.json: add sicky.infra.bun (driver + dsn).")
	fmt.Printf("    2. main.go: add MustInfra: []string{\"bun\"}, the --initdb FlagSwitch, and (model.%s{}).InitDB(ctx, false) inside initdb().\n", spec.ExportedName)
	fmt.Printf("    3. main.go: register the handler with httpSrv.Handle(handler.NewHTTP%s()).\n", spec.ExportedName)
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
