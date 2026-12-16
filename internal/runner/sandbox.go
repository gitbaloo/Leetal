package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Isolated reports whether programs run inside an operating system sandbox:
// no network, no access to the home directory, and nothing writable. Without
// it they are still limited in time, but can do anything the user can.
func (r *Runner) Isolated() bool { return r.sandbox() != "" }

// sandbox returns the path of a working bubblewrap, or "".
func (r *Runner) sandbox() string {
	r.boxOnce.Do(func() {
		if runtime.GOOS != "linux" {
			return
		}
		path, err := exec.LookPath("bwrap")
		if err != nil {
			return
		}
		// Some distributions install it but forbid the namespaces it needs.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		args := append(boxArgs(path, nil), "true")
		if exec.CommandContext(ctx, args[0], args[1:]...).Run() == nil {
			r.box = path
		}
	})
	return r.box
}

// boxArgs returns a bubblewrap command line. The directories in readable are
// made visible again after everything private has been hidden.
func boxArgs(box string, readable []string) []string {
	args := []string{box,
		"--unshare-all", "--die-with-parent", "--new-session",
		"--ro-bind", "/", "/",
		"--dev", "/dev", "--proc", "/proc",
		"--tmpfs", "/tmp", "--tmpfs", "/run", "--tmpfs", "/home", "--tmpfs", "/root",
	}
	if home, err := os.UserHomeDir(); err == nil && !within(home, "/home") && !within(home, "/root") {
		args = append(args, "--tmpfs", home)
	}
	for _, dir := range readable {
		if dir != "" && dir != "/" && !within(dir, "/usr") {
			args = append(args, "--ro-bind", dir, dir)
		}
	}
	return append(args, "--chdir", "/tmp", "--")
}

func within(path, parent string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// environment is what the learner's program sees. It starts from nothing so
// that API keys and other secrets in Leetal's own environment stay private.
func environment() []string {
	env := []string{
		"DOTNET_EnableDiagnostics=0", "DOTNET_CLI_TELEMETRY_OPTOUT=1", "DOTNET_GCHeapHardLimit=0x20000000",
		"DOTNET_TieredPGO=0", "LANG=C.UTF-8", "HOME=" + os.TempDir(),
	}
	for _, name := range []string{"PATH", "SystemRoot", "TEMP", "TMP", "DOTNET_ROOT", "LEETAL_DEBUG"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}
