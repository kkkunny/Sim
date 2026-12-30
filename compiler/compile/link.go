package compile

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kkkunny/go-llvm/target"
)

// LookupLinker 查找用于把目标文件链接为可执行文件的系统链接驱动
func LookupLinker() (string, error) {
	for _, name := range []string{"clang", "cc", "gcc"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("no linker driver found (tried clang, cc, gcc)")
}

func linkerIsClang(linker string) bool {
	base := strings.ToLower(filepath.Base(linker))
	if strings.Contains(base, "clang") {
		return true
	}
	out, err := exec.Command(linker, "--version").CombinedOutput()
	return err == nil && strings.Contains(strings.ToLower(string(out)), "clang")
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
