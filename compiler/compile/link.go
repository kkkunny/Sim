package compile

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/kkkunny/go-llvm/target"
)

var (
	lookupLinkerOnce sync.Once
	lookupLinkerPath string
	lookupLinkerErr  error

	linkerClangMu    sync.Mutex
	linkerClangCache = make(map[string]bool)
)

// LookupLinker 查找用于把目标文件链接为可执行文件的系统链接驱动
func LookupLinker() (string, error) {
	lookupLinkerOnce.Do(func() {
		for _, name := range []string{"clang", "cc", "gcc"} {
			if path, err := exec.LookPath(name); err == nil {
				lookupLinkerPath = path
				return
			}
		}
		lookupLinkerErr = fmt.Errorf("no linker driver found (tried clang, cc, gcc)")
	})
	return lookupLinkerPath, lookupLinkerErr
}

func linkerIsClang(linker string) bool {
	base := strings.ToLower(filepath.Base(linker))
	if strings.Contains(base, "clang") {
		return true
	}
	linkerClangMu.Lock()
	cached, ok := linkerClangCache[linker]
	linkerClangMu.Unlock()
	if ok {
		return cached
	}
	out, err := exec.Command(linker, "--version").CombinedOutput()
	isClang := err == nil && strings.Contains(strings.ToLower(string(out)), "clang")
	linkerClangMu.Lock()
	linkerClangCache[linker] = isClang
	linkerClangMu.Unlock()
	return isClang
}

func buildLinkerCommand(linker string, isClang bool, triple string, objPaths []string, output string) ([]string, error) {
	args := append(append([]string(nil), objPaths...), "-o", output)
	if triple == "" {
		return args, nil
	}
	normalized := target.NormalizeTriple(triple)
	native := target.NormalizeTriple(target.DefaultTriple())
	if normalized == "" || normalized == native {
		return args, nil
	}
	if !isClang {
		return nil, fmt.Errorf("cannot link for target %q with linker driver %q: cross-target linking requires clang with --target support", triple, filepath.Base(linker))
	}
	args = append([]string{"--target=" + normalized}, args...)
	return args, nil
}

func link(objPaths []string, output, triple string) error {
	linker, err := LookupLinker()
	if err != nil {
		return err
	}

	// 先在输出目录内生成临时可执行文件，成功后再原子替换目标
	outputDir := filepath.Dir(output)
	linkDir, err := os.MkdirTemp(outputDir, ".sim-link-*")
	if err != nil {
		return fmt.Errorf("create link temp directory: %w", err)
	}
	defer os.RemoveAll(linkDir)

	tmpOutput := filepath.Join(linkDir, filepath.Base(output))
	args, err := buildLinkerCommand(linker, linkerIsClang(linker), triple, objPaths, tmpOutput)
	if err != nil {
		return err
	}
	cmd := exec.Command(linker, args...)
	stderr, err := cmd.CombinedOutput()
	if err != nil {
		msg := string(stderr)
		if msg == "" {
			return fmt.Errorf("link executable with %s: %w", linker, err)
		}
		return fmt.Errorf("link executable with %s: %w\n%s", linker, err, msg)
	}
	if err := os.Rename(tmpOutput, output); err != nil {
		return fmt.Errorf("write executable %s: %w", output, err)
	}
	return nil
}
