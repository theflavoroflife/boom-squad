// wazero-check —— 把 wasm 那一列接到矩阵上（OVERVIEW §3.5 / 验收 ③）。
//
// 验收 ③ 原文是「wazero 加载 sim.wasm，步进 10,000 tick，hash 与原生一致」。
// 它其实是两件事，这个程序只做第一件：
//
//	wasm 里的 sim 算出和原生一样的哈希  ← 本程序。这件事能推翻选型。
//	wazero 通过 FFI 指针驱动 sim        ← hosts/wazero-ffi。这件事是管线。
//
// 所以这里**不碰 sim-ffi，不碰线性内存里的指针**。它跑的是 sim-check 这个
// WASI command module，只看它打印出来的哈希。管线的 bug 由那个程序暴露，
// 而选型的 bug 必须由这个程序暴露 —— 两件事混在一个程序里，失败时就分不清
// 「是 wasm 算错了」还是「是宿主把输入填错了」。
//
// 用法（从仓库根目录）：
//
//	go run ./hosts/wazero-check
//	go run ./hosts/wazero-check -ticks 10000 -v
//
// 退出码 0 = 两列一致，1 = 不一致或某一边自己就 FAIL。
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
)

// sim-check 的输出里，左边那一列和判定词是**不随语言变**的（见它的模块注释）。
// 这个解析器依赖那条约定；如果哪天有人把 `cell` 翻译了，这里会立刻解析失败
// 而不是静默放过 —— 解析失败也是一种"机制"。
type report struct {
	cells    map[string]uint64 // prefill 名 -> 最终状态哈希
	segments []uint64
	golden   uint64
	goldenOK bool // 是否真的做了 golden 比对（--ticks 非标准时会跳过）
	pass     bool
	raw      string
}

func parse(out string) (report, error) {
	r := report{cells: map[string]uint64{}}
	sawResult := false
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(strings.TrimRight(line, "\r"))
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "cell":
			if len(f) < 3 {
				return r, fmt.Errorf("malformed cell line: %q", line)
			}
			h, err := parseHash(f[2])
			if err != nil {
				return r, err
			}
			r.cells[f[1]] = h
		case "golden":
			// `golden m0 0x... OK` 或 `golden skipped (...)`
			if len(f) >= 3 && f[1] == "m0" {
				h, err := parseHash(f[2])
				if err != nil {
					return r, err
				}
				r.golden, r.goldenOK = h, true
			}
		case "segment":
			if len(f) >= 3 {
				if h, err := parseHash(f[len(f)-1]); err == nil {
					r.segments = append(r.segments, h)
				}
			}
		case "RESULT":
			if len(f) < 2 {
				return r, fmt.Errorf("malformed RESULT line: %q", line)
			}
			r.pass, sawResult = f[1] == "PASS", true
		}
	}
	if !sawResult {
		return r, errors.New("no RESULT line in output (did sim-check crash?)")
	}
	if len(r.cells) == 0 {
		return r, errors.New("no cell lines in output")
	}
	r.raw = out
	return r, nil
}

func parseHash(s string) (uint64, error) {
	return strconv.ParseUint(strings.TrimPrefix(s, "0x"), 16, 64)
}

// runWasm 跑 WASI command module，返回它的 stdout。
//
// 注意这里**不给文件系统、不给环境变量、不给时钟**：sim 是纯函数，
// 它不需要任何能力。沙箱越空，"宿主偷偷影响了结果"的可能性越小。
func runWasm(path string, args []string, verbose bool) (string, time.Duration, error) {
	code, err := os.ReadFile(path)
	if err != nil {
		return "", 0, err
	}

	ctx := context.Background()
	rt := wazero.NewRuntime(ctx)
	defer rt.Close(ctx)

	t0 := time.Now()
	compiled, err := rt.CompileModule(ctx, code)
	if err != nil {
		return "", 0, fmt.Errorf("compile: %w", err)
	}
	compileTime := time.Since(t0)
	if verbose {
		fmt.Printf("wasm     %s  %.1f KiB  compile=%v\n",
			path, float64(len(code))/1024, compileTime.Round(time.Millisecond))
		names := make([]string, 0, len(compiled.ImportedFunctions()))
		for _, f := range compiled.ImportedFunctions() {
			m, n, _ := f.Import()
			names = append(names, m+"."+n)
		}
		sort.Strings(names)
		// 导入表就是这个模块的全部权限。打出来是为了能看见它有多小。
		fmt.Printf("imports  %d  %s\n", len(names), strings.Join(names, " "))
	}

	wasi_snapshot_preview1.MustInstantiate(ctx, rt)

	var stdout, stderr bytes.Buffer
	cfg := wazero.NewModuleConfig().
		WithStdout(&stdout).
		WithStderr(&stderr).
		WithArgs(append([]string{"sim-check"}, args...)...)

	t1 := time.Now()
	// WASI command module：实例化即运行 `_start`。
	_, err = rt.InstantiateModule(ctx, compiled, cfg)
	runTime := time.Since(t1)

	if err != nil {
		var exitErr *sys.ExitError
		if errors.As(err, &exitErr) {
			// 非零退出是 sim-check 在报 FAIL，不是宿主出错 —— 让解析器去判。
			if exitErr.ExitCode() != 0 {
				fmt.Fprint(os.Stderr, stderr.String())
			}
		} else {
			return "", runTime, fmt.Errorf("instantiate: %w", err)
		}
	}
	return stdout.String(), runTime, nil
}

func runNative(path string, args []string) (string, time.Duration, error) {
	t0 := time.Now()
	out, err := exec.Command(path, args...).Output()
	d := time.Since(t0)
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return "", d, err
		}
		// 同上：非零退出交给解析器判。
	}
	return string(out), d, nil
}

// repoRoot 从当前目录往上找 `Cargo.toml`（workspace 的根）。
//
// 这样 `go run ./hosts/wazero-check` 和 `cd hosts/wazero-check && go run .`
// 是等价的 —— 默认路径指向构建产物，而构建产物的位置是相对仓库根的。
func repoRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "Cargo.toml")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "." // 找不到就当是当前目录，让 -wasm 显式指定
		}
		dir = parent
	}
}

// nativeName 是原生 sim-check 的默认位置。只有扩展名随平台变。
func nativeName() string {
	if runtime.GOOS == "windows" {
		return "target/release/sim-check.exe"
	}
	return "target/release/sim-check"
}

func main() {
	root := repoRoot()
	wasmPath := flag.String("wasm",
		filepath.Join(root, "target/wasm32-wasip1/release/sim-check.wasm"),
		"path to the sim-check wasm module")
	nativePath := flag.String("native", filepath.Join(root, nativeName()),
		"path to the native sim-check binary (empty to skip the comparison)")
	ticks := flag.Int("ticks", 0, "override the scenario tick count (0 = use the golden count)")
	verbose := flag.Bool("v", false, "print the wasm module's own output and its import table")
	flag.Parse()

	var args []string
	if *ticks > 0 {
		args = append(args, "--ticks", strconv.Itoa(*ticks))
	}
	if *verbose {
		args = append(args, "-v")
	}

	wasmOut, wasmDur, err := runWasm(*wasmPath, args, *verbose)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wazero-check: %v\n", err)
		os.Exit(2)
	}
	if *verbose {
		fmt.Print(indent("wasm   | ", wasmOut))
	}
	wasm, err := parse(wasmOut)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wazero-check: cannot read wasm output: %v\n%s\n", err, wasmOut)
		os.Exit(2)
	}

	ok := wasm.pass
	if !wasm.pass {
		fmt.Println("FAIL     the wasm column does not even agree with itself")
	}

	// ── 和原生那一列比 ──────────────────────────────────────────
	if *nativePath != "" {
		nativeOut, nativeDur, err := runNative(*nativePath, args)
		if err != nil {
			fmt.Fprintf(os.Stderr, "wazero-check: %v\n", err)
			os.Exit(2)
		}
		if *verbose {
			fmt.Print(indent("native | ", nativeOut))
		}
		native, err := parse(nativeOut)
		if err != nil {
			fmt.Fprintf(os.Stderr, "wazero-check: cannot read native output: %v\n", err)
			os.Exit(2)
		}
		if !native.pass {
			fmt.Println("FAIL     the native column does not even agree with itself")
			ok = false
		}

		// 逐格比对。少一格也是失败 —— 两列必须跑了同一组预填，
		// 否则"全都相等"可能只是因为比的格子少。
		names := make([]string, 0, len(native.cells))
		for n := range native.cells {
			names = append(names, n)
		}
		sort.Strings(names)
		if len(names) != len(wasm.cells) {
			fmt.Printf("FAIL     prefill count differs: native=%d wasm=%d\n",
				len(native.cells), len(wasm.cells))
			ok = false
		}
		for _, n := range names {
			w, present := wasm.cells[n]
			switch {
			case !present:
				fmt.Printf("cell     %-5s MISSING in the wasm column\n", n)
				ok = false
			case w != native.cells[n]:
				fmt.Printf("cell     %-5s native=%#016x wasm=%#016x  DIFFERS\n",
					n, native.cells[n], w)
				ok = false
			default:
				fmt.Printf("cell     %-5s %#016x  MATCH\n", n, w)
			}
		}

		if native.goldenOK != wasm.goldenOK {
			fmt.Println("FAIL     one column compared against golden and the other did not")
			ok = false
		} else if native.goldenOK && native.golden != wasm.golden {
			fmt.Printf("golden   native=%#016x wasm=%#016x  DIFFERS\n", native.golden, wasm.golden)
			ok = false
		}

		// 分段哈希也比：不一致时它能把范围缩到具体字段（§3.5b）。
		if len(native.segments) == len(wasm.segments) {
			for i := range native.segments {
				if native.segments[i] != wasm.segments[i] {
					fmt.Printf("segment  #%d native=%#016x wasm=%#016x  DIFFERS\n",
						i, native.segments[i], wasm.segments[i])
					ok = false
				}
			}
		}

		// 两个数不可比：native 含进程创建，wasm 是进程内调用。
		// 所以只报数，不报倍数 —— 一个会被误读的比值比没有比值更糟。
		fmt.Printf("timing   native=%v (incl. process spawn)  wasm=%v (in-process)\n",
			nativeDur.Round(time.Millisecond), wasmDur.Round(time.Millisecond))
	}

	fmt.Printf("RESULT   %s\n", map[bool]string{true: "PASS", false: "FAIL"}[ok])
	if !ok {
		os.Exit(1)
	}
}

func indent(prefix, s string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(strings.TrimRight(s, "\n"), "\n") {
		b.WriteString(prefix)
		b.WriteString(strings.TrimRight(line, "\r"))
		b.WriteByte('\n')
	}
	return b.String()
}
