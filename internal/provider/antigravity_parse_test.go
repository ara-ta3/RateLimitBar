package provider

import (
	"slices"
	"testing"
	"time"

	"ratelimitbar/internal/usage"
)

func TestParseAntigravityUsage(t *testing.T) {
	tests := []struct {
		name string
		json string
		want []usage.Window
	}{
		{
			name: "standard CLI usage report with Gemini and Claude/GPT",
			json: `{
				"conversation_id": "",
				"status": "SUCCESS",
				"response": "Synthetic quota report",
				"command": {
					"name": "usage",
					"data": {
						"description": "Models share limits",
						"groups": [
							{
								"name": "Claude and GPT models",
								"buckets": [
									{
										"id": "3p-weekly",
										"name": "Weekly Limit Remaining",
										"window": "weekly",
										"remaining_fraction": 0.89,
										"reset_time": "2026-09-17T02:38:46Z"
									},
									{
										"id": "3p-5h",
										"name": "Five Hour Limit Remaining",
										"window": "5h",
										"remaining_fraction": 1.0,
										"reset_time": "2026-09-13T05:29:19Z"
									}
								]
							},
							{
								"name": "Gemini Models",
								"buckets": [
									{
										"id": "gemini-weekly",
										"name": "Weekly Limit Remaining",
										"window": "weekly",
										"remaining_fraction": 0.86,
										"reset_time": "2026-09-17T18:40:27Z"
									},
									{
										"id": "gemini-5h",
										"name": "Five Hour Limit Remaining",
										"window": "5h",
										"remaining_fraction": 0.95,
										"reset_time": "2026-09-13T03:48:04Z"
									}
								]
							}
						]
					}
				}
			}`,
			want: []usage.Window{
				{Label: "Gemini 5h", UsedPercent: 5, ResetsAt: time.Date(2026, 9, 13, 3, 48, 4, 0, time.UTC)},
				{Label: "Gemini Weekly", UsedPercent: 14, ResetsAt: time.Date(2026, 9, 17, 18, 40, 27, 0, time.UTC)},
				{Label: "Claude/GPT 5h", UsedPercent: 0, ResetsAt: time.Date(2026, 9, 13, 5, 29, 19, 0, time.UTC)},
				{Label: "Claude/GPT Weekly", UsedPercent: 11, ResetsAt: time.Date(2026, 9, 17, 2, 38, 46, 0, time.UTC)},
			},
		},
		{
			name: "keeps versioned Gemini group name alongside ordinary Gemini",
			json: `{
				"status": "SUCCESS",
				"command": {
					"name": "usage",
					"data": {
						"groups": [
							{
								"name": "Gemini Models",
								"buckets": [
									{
										"id": "gemini-weekly",
										"name": "Weekly Limit Remaining",
										"window": "weekly",
										"remaining_fraction": 0.99
									}
								]
							},
							{
								"name": "Gemini 4 Argon",
								"buckets": [
									{
										"id": "gemini-argon-wtu-weekly",
										"name": "Gemini 4 Argon Weekly Limit",
										"window": "weekly",
										"remaining_fraction": 0.53,
										"reset_time": "2026-10-23T10:24:14Z"
									}
								]
							}
						]
					}
				}
			}`,
			want: []usage.Window{
				{Label: "Gemini Weekly", UsedPercent: 1},
				{Label: "Gemini 4 Argon Weekly", UsedPercent: 47, ResetsAt: time.Date(2026, 10, 23, 10, 24, 14, 0, time.UTC)},
			},
		},
		{
			name: "camelCase direct summary payload with nested remaining and epoch resetTime",
			json: `{
				"response": {
					"groups": [
						{
							"displayName": "Gemini Models",
							"buckets": [
								{
									"bucketId": "gemini-five-hour",
									"displayName": "Five Hour Limit",
									"remaining": {"remainingFraction": 0.25},
									"resetTime": 1768000000
								},
								{
									"bucketId": "gemini-disabled",
									"displayName": "Disabled",
									"disabled": true,
									"remainingFraction": 0.0
								},
								{
									"bucketId": "gemini-unknown",
									"displayName": "Unknown"
								}
							]
						}
					]
				}
			}`,
			want: []usage.Window{
				{Label: "Gemini 5h", UsedPercent: 75, ResetsAt: time.Unix(1768000000, 0).UTC()},
			},
		},
		{
			name: "clamps remaining fraction out of range",
			json: `{
				"groups": [
					{
						"name": "Gemini Models",
						"buckets": [
							{"id": "gemini-5h", "remaining_fraction": -0.2},
							{"id": "gemini-weekly", "remaining_fraction": 1.4}
						]
					}
				]
			}`,
			want: []usage.Window{
				{Label: "Gemini 5h", UsedPercent: 100},
				{Label: "Gemini Weekly", UsedPercent: 0},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseAntigravityUsage([]byte(tt.json))
			if err != nil {
				t.Fatalf("parseAntigravityUsage() error = %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("parseAntigravityUsage() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseAntigravityUsageReturnsErrorForUnusableResponse(t *testing.T) {
	inputs := []string{
		`not json`,
		`{}`,
		`{"status":"ERROR","command":{"name":"usage","data":{"groups":[]}}}`,
		`{"status":"SUCCESS","command":{"name":"other","data":{"groups":[{"name":"Gemini","buckets":[{"id":"gemini-5h","remaining_fraction":0.5}]}]}}}`,
		`{"status":"ERROR"}`,
		`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini","buckets":[{"id":"gemini-5h","disabled":true,"remaining_fraction":0.5}]}]}}}`,
		`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini","buckets":[{"id":"gemini-5h"}]}]}}}`,
	}

	for _, input := range inputs {
		if _, err := parseAntigravityUsage([]byte(input)); err == nil {
			t.Errorf("parseAntigravityUsage(%s) error = nil, want error", input)
		}
	}
}
