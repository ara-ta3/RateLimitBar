package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"ratelimitbar/internal/usage"
)

const (
	antigravityGroupGemini    = "Gemini"
	antigravityGroupClaudeGPT = "Claude/GPT"
)

// antigravityDefaultWindows は起動時に宣言する固定の Window ラベル。
// モデル固有のグループ（例: Gemini 4 Argon）は取得後に DynamicItems が追加する。
var antigravityDefaultWindows = []string{
	antigravityGroupGemini + " " + WindowFiveHour,
	antigravityGroupGemini + " " + WindowWeekly,
	antigravityGroupClaudeGPT + " " + WindowFiveHour,
	antigravityGroupClaudeGPT + " " + WindowWeekly,
}

func antigravityWindowLabels() []string { return slices.Clone(antigravityDefaultWindows) }

type antigravityCLIReport struct {
	Status   string                     `json:"status"`
	Command  *antigravityCLICommand     `json:"command"`
	Response json.RawMessage            `json:"response"`
	Summary  *antigravitySummaryPayload `json:"summary"`
	Groups   []antigravityGroupPayload  `json:"groups"`
}

type antigravityCLICommand struct {
	Name string                    `json:"name"`
	Data antigravitySummaryPayload `json:"data"`
}

type antigravitySummaryPayload struct {
	Description string                    `json:"description"`
	Groups      []antigravityGroupPayload `json:"groups"`
}

type antigravityGroupPayload struct {
	Name           string                     `json:"name"`
	DisplayName    string                     `json:"display_name"`
	DisplayNameAlt string                     `json:"displayName"`
	Buckets        []antigravityBucketPayload `json:"buckets"`
}

func (g antigravityGroupPayload) title() string {
	return firstNonEmpty(g.DisplayName, g.DisplayNameAlt, g.Name)
}

type antigravityBucketPayload struct {
	ID                  string                       `json:"id"`
	BucketID            string                       `json:"bucket_id"`
	BucketIDAlt         string                       `json:"bucketId"`
	Name                string                       `json:"name"`
	DisplayName         string                       `json:"display_name"`
	DisplayNameAlt      string                       `json:"displayName"`
	Window              string                       `json:"window"`
	Disabled            bool                         `json:"disabled"`
	RemainingFraction   *float64                     `json:"remaining_fraction"`
	RemainingFractionCC *float64                     `json:"remainingFraction"`
	Remaining           *antigravityRemainingPayload `json:"remaining"`
	ResetTime           json.RawMessage              `json:"reset_time"`
	ResetTimeAlt        json.RawMessage              `json:"resetTime"`
}

type antigravityRemainingPayload struct {
	RemainingFraction   *float64 `json:"remaining_fraction"`
	RemainingFractionCC *float64 `json:"remainingFraction"`
	Case                string   `json:"case"`
	Value               *float64 `json:"value"`
}

func (b antigravityBucketPayload) bucketID() string {
	return firstNonEmpty(b.BucketID, b.BucketIDAlt, b.ID)
}

func (b antigravityBucketPayload) title() string {
	return firstNonEmpty(b.DisplayName, b.DisplayNameAlt, b.Name, b.bucketID())
}

func (b antigravityBucketPayload) remainingFraction() (float64, bool) {
	if b.RemainingFraction != nil {
		return *b.RemainingFraction, true
	}
	if b.RemainingFractionCC != nil {
		return *b.RemainingFractionCC, true
	}
	if b.Remaining != nil {
		if b.Remaining.RemainingFraction != nil {
			return *b.Remaining.RemainingFraction, true
		}
		if b.Remaining.RemainingFractionCC != nil {
			return *b.Remaining.RemainingFractionCC, true
		}
		if b.Remaining.Case == "remainingFraction" && b.Remaining.Value != nil {
			return *b.Remaining.Value, true
		}
	}
	return 0, false
}

func (b antigravityBucketPayload) rawResetTime() json.RawMessage {
	if len(bytes.TrimSpace(b.ResetTime)) > 0 {
		return b.ResetTime
	}
	return b.ResetTimeAlt
}

// parseAntigravityUsage は `agy usage --json` の出力から Window 一覧を組み立てる。
func parseAntigravityUsage(data []byte) ([]usage.Window, error) {
	var report antigravityCLIReport
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, fmt.Errorf("parse antigravity usage: %w", err)
	}

	var groups []antigravityGroupPayload
	switch {
	case report.Command != nil:
		if report.Status != "SUCCESS" || report.Command.Name != "usage" {
			return nil, fmt.Errorf("antigravity usage report failed (status=%q, command=%q)", report.Status, report.Command.Name)
		}
		groups = report.Command.Data.Groups
	case report.Status != "":
		return nil, fmt.Errorf("antigravity usage report missing command data (status=%q)", report.Status)
	case len(bytes.TrimSpace(report.Response)) > 0 && bytes.TrimSpace(report.Response)[0] == '{':
		var resp antigravitySummaryPayload
		if err := json.Unmarshal(report.Response, &resp); err != nil {
			return nil, fmt.Errorf("parse antigravity response: %w", err)
		}
		groups = resp.Groups
	case report.Summary != nil:
		groups = report.Summary.Groups
	default:
		groups = report.Groups
	}

	if len(groups) == 0 {
		return nil, errors.New("antigravity usage response has no quota groups")
	}

	type rankedGroup struct {
		rank  int
		title string
		group antigravityGroupPayload
	}
	ranked := make([]rankedGroup, 0, len(groups))
	for _, g := range groups {
		title := normalizeAntigravityGroupTitle(g.title())
		ranked = append(ranked, rankedGroup{
			rank:  antigravityGroupRank(title),
			title: title,
			group: g,
		})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		return ranked[i].rank < ranked[j].rank
	})

	var windows []usage.Window
	seen := map[string]bool{}
	for _, rg := range ranked {
		type rankedBucket struct {
			rank   int
			label  string
			window usage.Window
		}
		var buckets []rankedBucket
		for _, b := range rg.group.Buckets {
			if b.Disabled {
				continue
			}
			remaining, ok := b.remainingFraction()
			if !ok || math.IsNaN(remaining) || math.IsInf(remaining, 0) {
				continue
			}
			clamped := max(0.0, min(1.0, remaining))
			usedPercent := int(math.Round((1.0 - clamped) * 100))

			rank, cadence := antigravityBucketCadence(b)
			label := strings.TrimSpace(rg.title + " " + cadence)
			if label == "" {
				continue
			}
			w := usage.Window{
				Label:       label,
				UsedPercent: usedPercent,
			}
			if resetsAt, ok := parseAntigravityResetTime(b.rawResetTime()); ok {
				w.ResetsAt = resetsAt
			}
			buckets = append(buckets, rankedBucket{rank: rank, label: label, window: w})
		}
		sort.SliceStable(buckets, func(i, j int) bool {
			return buckets[i].rank < buckets[j].rank
		})
		for _, b := range buckets {
			if seen[b.label] {
				continue
			}
			seen[b.label] = true
			windows = append(windows, b.window)
		}
	}

	if len(windows) == 0 {
		return nil, errors.New("antigravity usage response has no active quota buckets")
	}
	return windows, nil
}

func normalizeAntigravityGroupTitle(raw string) string {
	title := strings.TrimSpace(raw)
	if title == "" {
		return "Quota"
	}
	lower := strings.ToLower(title)
	if strings.Contains(lower, "gemini") && !containsDigit(title) {
		return antigravityGroupGemini
	}
	if strings.Contains(lower, "claude") || strings.Contains(lower, "gpt") {
		return antigravityGroupClaudeGPT
	}
	return title
}

func antigravityGroupRank(title string) int {
	switch title {
	case antigravityGroupGemini:
		return 0
	case antigravityGroupClaudeGPT:
		return 1
	default:
		return 2
	}
}

var antigravitySessionCadenceAliases = []string{"session", "5h", "5-hour", "five hour", "five-hour"}

func antigravityBucketCadence(b antigravityBucketPayload) (int, string) {
	explicit := strings.TrimSpace(b.Window)
	var rawCandidates []string
	if explicit != "" {
		rawCandidates = []string{explicit}
	} else {
		rawCandidates = []string{b.bucketID(), b.title()}
	}
	candidates := make([]string, 0, len(rawCandidates))
	for _, c := range rawCandidates {
		if norm := normalizeAntigravityCadence(c); norm != "" {
			candidates = append(candidates, norm)
		}
	}
	matches := func(alias string) bool {
		for _, c := range candidates {
			if c == alias || strings.HasSuffix(c, "-"+alias) {
				return true
			}
		}
		return false
	}
	for _, alias := range antigravitySessionCadenceAliases {
		if matches(alias) {
			return 0, WindowFiveHour
		}
	}
	if matches("weekly") {
		return 1, WindowWeekly
	}
	return 2, b.title()
}

func normalizeAntigravityCadence(value string) string {
	norm := strings.ToLower(strings.TrimSpace(value))
	norm = strings.ReplaceAll(norm, "_", "-")
	norm = strings.TrimSuffix(norm, " limit")
	norm = strings.TrimSuffix(norm, "-limit")
	return strings.TrimSpace(norm)
}

func parseAntigravityResetTime(raw json.RawMessage) (time.Time, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return time.Time{}, false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			return time.Time{}, false
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t, true
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t, true
		}
		if sec, err := strconv.ParseInt(s, 10, 64); err == nil && sec > 0 {
			return time.Unix(sec, 0).UTC(), true
		}
		return time.Time{}, false
	}
	var sec float64
	if err := json.Unmarshal(trimmed, &sec); err == nil && sec > 0 && !math.IsNaN(sec) && !math.IsInf(sec, 0) {
		whole, frac := math.Modf(sec)
		return time.Unix(int64(whole), int64(math.Round(frac*float64(time.Second)))).UTC(), true
	}
	return time.Time{}, false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func containsDigit(s string) bool {
	for i := range len(s) {
		if s[i] >= '0' && s[i] <= '9' {
			return true
		}
	}
	return false
}
