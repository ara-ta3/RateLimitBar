package provider

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"ratelimitbar/internal/usage"
)

// DefaultAntigravityTimeout は、Fetch 1回分の上限。
const DefaultAntigravityTimeout = 20 * time.Second

// AntigravityRunner は `agy usage --json` を実行し、標準出力を返す。
type AntigravityRunner func(ctx context.Context) ([]byte, error)

type antigravity struct {
	run     AntigravityRunner
	timeout time.Duration
}

// NewAntigravity は、PATH 上の agy から使用率を取得する Provider を返す。
func NewAntigravity() Provider {
	return NewAntigravityWithPath(nil)
}

func NewAntigravityWithPath(path func() string) Provider {
	return NewAntigravityWithRunner(func(ctx context.Context) ([]byte, error) {
		configured := ""
		if path != nil {
			configured = path()
		}
		executable, err := ResolveExecutable("agy", configured)
		if err != nil {
			return nil, err
		}
		return runAntigravity(ctx, string(executable))
	}, DefaultAntigravityTimeout)
}

func NewAntigravityWithRunner(run AntigravityRunner, timeout time.Duration) Provider {
	return antigravity{run: run, timeout: timeout}
}

func (antigravity) Name() string { return "Antigravity" }

func (a antigravity) Fetch(ctx context.Context) (usage.Usage, error) {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()

	out, err := a.run(ctx)
	if err != nil {
		return usage.Usage{}, err
	}
	windows, err := parseAntigravityUsage(out)
	if err != nil {
		return usage.Usage{}, err
	}
	return usage.Usage{Windows: windows}, nil
}

func runAntigravity(ctx context.Context, path string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, path, "usage", "--json")
	cmd.Env = append(os.Environ(),
		"AGY_CLI_DISABLE_AUTO_UPDATE=true",
		"BROWSER=/usr/bin/false",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("run agy usage: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("run agy usage: %w", err)
	}
	return stdout.Bytes(), nil
}
