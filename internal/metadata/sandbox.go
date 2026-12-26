package metadata

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "unsafe" // for go:linkname

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	_ "go.senan.xyz/taglib"
)

// TagLib builds an object for every small part of a file. A crafted file of a few megabytes can
// have millions of them, which takes minutes and gigabytes. TagLib runs as WASM, so the runtime
// can stop that, but the taglib package neither sets a limit nor lets its caller set one. So its
// runtime is replaced by one that has limits. TestLimitsOfTagLib notices if an update of the
// package breaks that.
const (
	memoryLimit = 512 << 20 // This is enough for a cover of about 60 MB.
	// writeLimit is for copies of files that TagLib could read. A large one takes its time on a
	// slow disk, because the audio has to move for longer tags.
	writeLimit = 10 * time.Minute
)

var readLimit = 30 * time.Second // Tests change it.

//go:linkname taglibRuntime go.senan.xyz/taglib.getRuntimeOnce
var taglibRuntime func() (tagRuntime, error)

//go:linkname taglibBinary go.senan.xyz/taglib.binary
var taglibBinary []byte

// tagRuntime has the same layout as the taglib package's own type for this.
type tagRuntime struct {
	wazero.Runtime
	wazero.CompiledModule
}

func init() { taglibRuntime = sync.OnceValues(newTagRuntime) }

func newTagRuntime() (r tagRuntime, err error) {
	ctx := context.Background()
	// Compiling takes a second, so the taglib package keeps the result in this folder too.
	cache, err := wazero.NewCompilationCacheWithDir(filepath.Join(os.TempDir(), "go-taglib-wasm-"+strconv.Itoa(os.Getuid())))
	if err != nil {
		cache = wazero.NewCompilationCache()
	}
	const page = 64 << 10
	runtime := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().WithCompilationCache(cache).
		WithMemoryLimitPages(memoryLimit/page).WithCloseOnContextDone(true))
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, runtime); err != nil {
		return r, err
	}
	// C++ exceptions, such as for a lack of memory, end the call.
	_, err = runtime.NewHostModuleBuilder("env").
		NewFunctionBuilder().WithFunc(func(int32) int32 { panic("__cxa_allocate_exception") }).Export("__cxa_allocate_exception").
		NewFunctionBuilder().WithFunc(func(int32, int32, int32) { panic("__cxa_throw") }).Export("__cxa_throw").
		Instantiate(ctx)
	if err != nil {
		return r, err
	}
	r.Runtime = limitedRuntime{runtime}
	r.CompiledModule, err = runtime.CompileModule(ctx, taglibBinary)
	return r, err
}

// The taglib package calls everything without a deadline. These add one to each call.
type (
	limitedRuntime  struct{ wazero.Runtime }
	limitedModule   struct{ api.Module }
	limitedFunction struct {
		api.Function
		limit time.Duration
	}
)

func (r limitedRuntime) InstantiateModule(ctx context.Context, compiled wazero.CompiledModule, config wazero.ModuleConfig) (api.Module, error) {
	module, err := r.Runtime.InstantiateModule(ctx, compiled, config)
	if err != nil {
		return nil, err
	}
	return limitedModule{module}, nil
}

func (m limitedModule) ExportedFunction(name string) api.Function {
	limit := readLimit
	if strings.HasPrefix(name, "taglib_file_write") {
		limit = writeLimit
	}
	return limitedFunction{m.Module.ExportedFunction(name), limit}
}

func (f limitedFunction) Call(ctx context.Context, params ...uint64) ([]uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, f.limit)
	defer cancel()
	return f.Function.Call(ctx, params...)
}
