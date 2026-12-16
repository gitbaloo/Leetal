package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

func output(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "DOTNET_CLI_TELEMETRY_OPTOUT=1", "DOTNET_NOLOGO=1")
	isolateProcess(cmd)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func (r *Runner) findPython(ctx context.Context) (*tool, error) {
	const probe = `import json,sys; print(json.dumps([sys.version_info[:3], sys.executable, sys.prefix, sys.base_prefix]))`
	names := []string{"python3", "python"}
	if runtime.GOOS == "windows" {
		names = []string{"python", "python3"}
	}
	old := ""
	for _, name := range names {
		out, err := output(ctx, name, "-I", "-c", probe)
		if err != nil {
			continue
		}
		var version [3]int
		var exe, prefix, base string
		if json.Unmarshal([]byte(out), &[]any{&version, &exe, &prefix, &base}) != nil {
			continue
		}
		text := fmt.Sprintf("%d.%d.%d", version[0], version[1], version[2])
		if version[0] != 3 || version[1] < 8 {
			old = text
			continue
		}
		script, err := r.helper("tracer.py", pythonTracer)
		if err != nil {
			return nil, err
		}
		return &tool{version: text, command: []string{exe, "-I", "-X", "utf8", script}, needs: []string{prefix, base}}, nil
	}
	if old != "" {
		return nil, fmt.Errorf("Python %s is too old. Install Python 3.8 or newer", old)
	}
	return nil, errors.New("Python was not found. Install Python 3.8 or newer and make sure it is on your PATH")
}

type install struct {
	version string
	dir     string
	major   int
}

// parseInstalls reads `dotnet --list-sdks` ("8.0.1 [/path]") and
// `dotnet --list-runtimes` ("Microsoft.NETCore.App 8.0.1 [/path]").
func parseInstalls(list, prefix string) []install {
	var found []install
	for _, line := range strings.Split(list, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		version, rest, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, prefix)), " [")
		if !ok {
			continue
		}
		major, _, _ := strings.Cut(version, ".")
		n, err := strconv.Atoi(major)
		if err != nil {
			continue
		}
		found = append(found, install{version: version, dir: filepath.Join(strings.TrimSuffix(rest, "]"), version), major: n})
	}
	return found
}

func (r *Runner) findDotnet(ctx context.Context) (*tool, error) {
	missing := errors.New("the .NET SDK was not found. Install the .NET 8 SDK or newer and make sure dotnet is on your PATH")
	exe, err := exec.LookPath("dotnet")
	if err != nil {
		return nil, missing
	}
	sdks, err := output(ctx, exe, "--list-sdks")
	if err != nil {
		return nil, missing
	}
	runtimes, err := output(ctx, exe, "--list-runtimes")
	if err != nil {
		return nil, missing
	}
	shared := parseInstalls(runtimes, "Microsoft.NETCore.App ")
	all := parseInstalls(sdks, "")
	for i := len(all) - 1; i >= 0; i-- { // newest last
		sdk := all[i]
		roslyn := filepath.Join(sdk.dir, "Roslyn", "bincore")
		if _, err := os.Stat(filepath.Join(roslyn, "csc.dll")); err != nil || sdk.major < 8 {
			continue
		}
		for j := len(shared) - 1; j >= 0; j-- {
			if shared[j].major != sdk.major {
				continue
			}
			host, err := r.buildHost(ctx, exe, sdk, shared[j], roslyn)
			if err != nil {
				return nil, err
			}
			real, err := filepath.EvalSymlinks(exe)
			if err != nil {
				real = exe
			}
			return &tool{
				version: sdk.version,
				command: []string{exe, host, roslyn},
				needs:   []string{filepath.Dir(real), filepath.Dir(filepath.Dir(sdk.dir))},
			}, nil
		}
	}
	if len(all) > 0 {
		return nil, fmt.Errorf(".NET SDK %s cannot be used. Install the .NET 8 SDK or newer", all[len(all)-1].version)
	}
	return nil, missing
}

// buildHost compiles the C# host with the SDK's own compiler. Calling the
// compiler directly avoids a project file, NuGet, and any network access.
func (r *Runner) buildHost(ctx context.Context, exe string, sdk, shared install, roslyn string) (string, error) {
	source, err := r.helper("host.cs", csharpHost)
	if err != nil {
		return "", err
	}
	target := filepath.Join(filepath.Dir(source), "net"+sdk.version)
	host := filepath.Join(target, "host.dll")
	if _, err := os.Stat(host); err == nil {
		return host, nil
	}
	tmp, err := os.MkdirTemp(filepath.Dir(source), "build-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)

	lines := []string{"-nologo", "-target:exe", "-langversion:latest", "-nullable:disable", "-optimize+", "-nowarn:1701,1702",
		quoteArg("-out:", filepath.Join(tmp, "host.dll"))}
	libs, err := filepath.Glob(filepath.Join(shared.dir, "*.dll"))
	if err != nil {
		return "", err
	}
	for _, lib := range libs {
		name := filepath.Base(lib)
		managed := strings.HasPrefix(name, "System.") && !strings.Contains(name, ".Native.") ||
			name == "mscorlib.dll" || name == "netstandard.dll" || name == "Microsoft.CSharp.dll" || name == "Microsoft.Win32.Primitives.dll"
		if managed {
			lines = append(lines, quoteArg("-r:", lib))
		}
	}
	lines = append(lines,
		quoteArg("-r:", filepath.Join(roslyn, "Microsoft.CodeAnalysis.dll")),
		quoteArg("-r:", filepath.Join(roslyn, "Microsoft.CodeAnalysis.CSharp.dll")),
		quoteArg("", source))
	rsp := filepath.Join(tmp, "host.rsp")
	if err := os.WriteFile(rsp, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		return "", err
	}
	if out, err := output(ctx, exe, filepath.Join(roslyn, "csc.dll"), "@"+rsp); err != nil {
		return "", fmt.Errorf("could not prepare C# support with .NET SDK %s: %w\n%s", sdk.version, err, out)
	}
	config := fmt.Sprintf(`{"runtimeOptions":{"tfm":"net%d.0","framework":{"name":"Microsoft.NETCore.App","version":%q}}}`, shared.major, shared.version)
	if err := os.WriteFile(filepath.Join(tmp, "host.runtimeconfig.json"), []byte(config), 0o644); err != nil {
		return "", err
	}
	// Renaming a finished directory means an interrupted build is never reused.
	if err := os.Rename(tmp, target); err != nil {
		if _, statErr := os.Stat(host); statErr == nil {
			return host, nil // another instance built it first
		}
		return "", err
	}
	return host, nil
}

func quoteArg(flag, path string) string { return flag + `"` + path + `"` }
