package extensions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/experimental/sysfs"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

// RunWorkerCommand runs the worker for the arguments
// `<module> <workspace> [<compilation-cache>]` that Runner passes.
func RunWorkerCommand(ctx context.Context, arguments []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(arguments) != 2 && len(arguments) != 3 {
		return errors.New("usage: velvet-server extension-worker <module> <workspace> [<compilation-cache>]")
	}
	compilationCache := ""
	if len(arguments) == 3 {
		compilationCache = arguments[2]
	}
	return RunWorker(ctx, arguments[0], arguments[1], compilationCache, stdin, stdout, stderr)
}

// RunWorker executes one WASI module with no host network and only the supplied
// extension-owned workspace mounted at /data. It is launched in a separate OS
// process by Runner so a module cannot access Core memory or process state.
//
// A compilation cache directory, when given, keeps the module's compiled code
// between worker processes, keyed by the module's hash and the wazero version,
// so each broker round no longer recompiles the module. The directory lies
// outside every workspace, so no module can reach it. A cache that cannot be
// opened only costs the compile.
func RunWorker(ctx context.Context, modulePath, workspace, compilationCache string, stdin io.Reader, stdout, stderr io.Writer) error {
	filesystem, err := openRootedFS(workspace)
	if err != nil {
		return fmt.Errorf("open confined extension workspace: %w", err)
	}
	defer filesystem.Close()
	module, err := os.ReadFile(modulePath)
	if err != nil {
		return fmt.Errorf("read extension module: %w", err)
	}
	runtimeConfig := wazero.NewRuntimeConfig().WithMemoryLimitPages(4096).WithCloseOnContextDone(true)
	if compilationCache != "" {
		if cache, err := wazero.NewCompilationCacheWithDir(compilationCache); err == nil {
			defer cache.Close(ctx)
			runtimeConfig = runtimeConfig.WithCompilationCache(cache)
		}
	}
	runtime := wazero.NewRuntimeWithConfig(ctx, runtimeConfig)
	defer runtime.Close(ctx)
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, runtime); err != nil {
		return fmt.Errorf("initialize extension WASI: %w", err)
	}
	compiled, err := runtime.CompileModule(ctx, module)
	if err != nil {
		return fmt.Errorf("compile extension module: %w", err)
	}
	defer compiled.Close(ctx)
	moduleConfig := wazero.NewModuleConfig().
		WithStdin(stdin).WithStdout(stdout).WithStderr(stderr).
		WithFSConfig(wazero.NewFSConfig().(sysfs.FSConfig).WithSysFSMount(filesystem, "/data")).
		WithEnv("VELVET_EXTENSION_DATA", "/data").WithEnv("VELVET_EXTENSION_CONTRACT", ContractVersion)
	if _, err := runtime.InstantiateModule(ctx, compiled, moduleConfig); err != nil {
		return fmt.Errorf("execute extension module: %w", err)
	}
	return nil
}
