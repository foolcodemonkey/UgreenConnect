package netctl

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Runner interface {
	Run(name string, args ...string) (string, error)
	WriteKeyFile(path, content string) error
}

type ExecRunner struct {
	DryRun bool
}

func (r *ExecRunner) Run(name string, args ...string) (string, error) {
	if r.DryRun {
		log.Printf("[dry-run] %s %s", name, strings.Join(args, " "))
		return "", nil
	}
	cmd := exec.Command(name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err != nil {
		return out.String(), fmt.Errorf("exec %s %s: %w (output: %s)", name, strings.Join(args, " "), err, strings.TrimSpace(out.String()))
	}
	return out.String(), nil
}

func (r *ExecRunner) WriteKeyFile(path, content string) error {
	if r.DryRun {
		log.Printf("[dry-run] write key file %s", path)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strings.TrimSpace(content)+"\n"), 0o600)
}
