package provider_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"ratelimitbar/internal/provider"
	"ratelimitbar/internal/usage"
)

const sampleAntigravityJSON = `{
	"status": "SUCCESS",
	"command": {
		"name": "usage",
		"data": {
			"groups": [
				{
					"name": "Gemini Models",
					"buckets": [
						{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.8, "reset_time": "2026-09-13T03:48:04Z"},
						{"id": "gemini-weekly", "window": "weekly", "remaining_fraction": 0.6, "reset_time": "2026-09-17T18:40:27Z"}
					]
				}
			]
		}
	}
}`

func TestAntigravityFetchParsesRunnerOutput(t *testing.T) {
	p := provider.NewAntigravityWithRunner(func(context.Context) ([]byte, error) {
		return []byte(sampleAntigravityJSON), nil
	}, time.Second)

	got, err := p.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	want := []usage.Window{
		{Label: "Gemini 5h", UsedPercent: 20, ResetsAt: time.Date(2026, 9, 13, 3, 48, 4, 0, time.UTC)},
		{Label: "Gemini Weekly", UsedPercent: 40, ResetsAt: time.Date(2026, 9, 17, 18, 40, 27, 0, time.UTC)},
	}
	if !slices.Equal(got.Windows, want) {
		t.Fatalf("Windows = %+v, want %+v", got.Windows, want)
	}
}

func TestAntigravityFetchRespectsTimeout(t *testing.T) {
	p := provider.NewAntigravityWithRunner(func(ctx context.Context) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}, 20*time.Millisecond)

	if _, err := p.Fetch(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Fetch() error = %v, want DeadlineExceeded", err)
	}
}

func TestAntigravityWithPathRunsConfiguredCLIWithSafeEnv(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "agy")
	argsFile := filepath.Join(dir, "args.txt")
	envFile := filepath.Join(dir, "env.txt")
	body := "#!/bin/sh\n" +
		"printf '%s' \"$*\" > \"" + argsFile + "\"\n" +
		"printf '%s|%s' \"$AGY_CLI_DISABLE_AUTO_UPDATE\" \"$BROWSER\" > \"" + envFile + "\"\n" +
		"cat <<'EOF'\n" + sampleAntigravityJSON + "\nEOF\n"
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}

	p := provider.NewAntigravityWithPath(func() string { return script })
	got, err := p.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if len(got.Windows) != 2 {
		t.Fatalf("len(Windows) = %d, want 2", len(got.Windows))
	}
	argsBytes, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(argsBytes) != "usage --json" {
		t.Errorf("CLI args = %q, want %q", string(argsBytes), "usage --json")
	}
	envBytes, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(envBytes) != "true|/usr/bin/false" {
		t.Errorf("CLI env = %q, want %q", string(envBytes), "true|/usr/bin/false")
	}
}

func TestAntigravityWithPathReturnsExecutableUnavailableWhenMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	p := provider.NewAntigravity()

	if _, err := p.Fetch(context.Background()); !errors.Is(err, provider.ErrExecutableUnavailable) {
		t.Fatalf("Fetch() error = %v, want ErrExecutableUnavailable", err)
	}
}
