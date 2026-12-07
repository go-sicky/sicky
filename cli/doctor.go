/**
 * @file doctor.go
 * @package cli
 * @author Dr.NP <np@herewe.tech>
 * @since 09/06/2026
 */

package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"

	"github.com/spf13/pflag"
)

// doctorCheck is one `sicky doctor` probe. The JSON tags are a public
// contract: scripts consume `sicky doctor --json`, so renaming a field is a
// breaking change rather than a cosmetic one.
type doctorCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// doctorReport is the `sicky doctor --json` envelope. OK mirrors the exit
// code (0 for true, 1 for false) so a consumer can rely on either.
type doctorReport struct {
	OK     bool          `json:"ok"`
	Checks []doctorCheck `json:"checks"`
}

func doctorRun(args []string) int {
	fs := pflag.NewFlagSet("doctor", pflag.ContinueOnError)
	configFlag := fs.StringP("config", "C", "config", "Config file to validate")
	jsonOut := fs.Bool("json", false, "Emit machine-readable JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return 0
		}

		fmt.Fprintf(os.Stderr, "sicky doctor: %s\n", err.Error())

		return 1
	}

	checks := collectDoctorChecks(*configFlag)

	fail := 0
	for _, c := range checks {
		if !c.OK {
			fail++
		}
	}

	if *jsonOut {
		return writeDoctorJSON(checks, fail == 0)
	}

	// Text output is unchanged from the pre-JSON implementation: the shape
	// (`  [ok] name detail`) is what operators and existing scripts read.
	for _, c := range checks {
		status := "ok"
		if !c.OK {
			status = "FAIL"
		}

		fmt.Printf("  [%s] %s %s\n", status, c.Name, c.Detail)
	}

	if fail > 0 {
		return 1
	}

	fmt.Println("  doctor: all required checks passed")

	return 0
}

// collectDoctorChecks runs every probe in the documented order. Checks are
// collected before printing so the text and JSON renderers share one result
// set (and one failure count).
func collectDoctorChecks(configFlag string) []doctorCheck {
	checks := make([]doctorCheck, 0, 7)
	check := func(name string, ok bool, detail string) {
		checks = append(checks, doctorCheck{Name: name, OK: ok, Detail: detail})
	}

	// go toolchain.
	if p, err := exec.LookPath("go"); err != nil {
		check("go", false, "not in PATH")
	} else {
		out, _ := exec.Command("go", "version").CombinedOutput()
		check("go", true, string(out)+fmt.Sprintf("(%s)", p))
	}

	// protoc (optional).
	if _, err := exec.LookPath("protoc"); err != nil {
		check("protoc", true, "not found (optional; needed for `sicky proto build`)")
	} else {
		check("protoc", true, "found")
	}

	// docker (optional).
	if _, err := exec.LookPath("docker"); err != nil {
		check("docker", true, "not found (optional)")
	} else {
		check("docker", true, "found")
	}

	// go.mod presence.
	if _, err := os.Stat("go.mod"); err != nil {
		check("go.mod", true, "not found (run `sicky new` or run inside a project)")
	} else {
		check("go.mod", true, "found ("+detectModule()+")")
	}

	// config validation (best effort).
	if _, _, err := loadConfigFile(configFlag, "json"); err != nil {
		check("config", true, fmt.Sprintf("no readable %s.json in CWD (optional): %s", configFlag, err.Error()))
	} else {
		check("config", true, configFlag+".json readable")
	}

	// Common ports.
	for _, port := range []string{":3000", ":8888"} {
		ln, err := net.Listen("tcp", port)
		if err != nil {
			check("port "+port, true, "in use (server may already run)")
			continue
		}

		_ = ln.Close()
		check("port "+port, true, "free")
	}

	return checks
}

// writeDoctorJSON renders the report and maps the overall result onto the
// same exit code the text renderer uses. Marshal cannot fail for this struct
// (only strings and bools), but the error is still reported rather than
// swallowed so a future field can never silently produce empty output.
func writeDoctorJSON(checks []doctorCheck, ok bool) int {
	data, err := json.MarshalIndent(doctorReport{OK: ok, Checks: checks}, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "sicky doctor: %s\n", err.Error())

		return 1
	}

	fmt.Println(string(data))

	if !ok {
		return 1
	}

	return 0
}

// infoReport is the `sicky info --json` payload. Keys are snake_case to match
// the rest of the CLI's machine-readable output.
type infoReport struct {
	Version   string `json:"version"`
	Branch    string `json:"branch"`
	Commit    string `json:"commit"`
	BuildTime string `json:"build_time"`
	Go        string `json:"go"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	Module    string `json:"module"`
	Project   string `json:"project"`
}

func infoRun(args []string) int {
	fs := pflag.NewFlagSet("info", pflag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "Emit machine-readable JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return 0
		}

		fmt.Fprintf(os.Stderr, "sicky info: %s\n", err.Error())

		return 1
	}

	info := infoReport{
		Version:   Version,
		Branch:    Branch,
		Commit:    Commit,
		BuildTime: BuildTime,
		Go:        runtime.Version(),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		Module:    detectModule(),
		Project:   detectProjectName(),
	}

	if *jsonOut {
		data, err := json.MarshalIndent(info, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "sicky info: %s\n", err.Error())

			return 1
		}

		fmt.Println(string(data))

		return 0
	}

	// Text output is unchanged; keep the column padding byte-for-byte.
	fmt.Printf("sicky %s (%s, %s)\n", info.Version, info.Branch, info.Commit)
	fmt.Printf("  built:   %s\n", info.BuildTime)
	fmt.Printf("  go:      %s %s/%s\n", info.Go, info.OS, info.Arch)
	fmt.Printf("  module:  %s\n", info.Module)
	fmt.Printf("  project: %s\n", info.Project)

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
