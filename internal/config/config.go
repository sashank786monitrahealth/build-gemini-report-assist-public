// Package config reads all settings from the environment and rejects unsafe values.
package config

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Port string
	Mode string // "fixture" (no cloud calls) or "live"

	Project         string
	LiveModel       string
	LiveLocation    string
	CheckerModel    string
	CheckerLocation string
	TTSModel        string // speaks app-owned lines in the same named voice; "" uses the browser voice
	TTSLocation     string
	VoiceName       string
	VoiceMode       string // "verified" or "device"

	LogStore  string // "local" or "gcs"
	LogDir    string
	LogBucket string
	LogPrefix string

	EvidenceSource   string // "fixtures" or "gcs"
	EvidenceBucket   string
	EvidencePrefix   string
	EvidenceIndexKey string

	AccessCode    string
	StaffCode     string
	JudgeCode     string // optional: opens both pages through a private link
	SessionSecret string

	AppBudgetUSD  float64
	CallBudgetUSD float64
	CallWarnUSD   float64
	CallCutUSD    float64
	CallMax       time.Duration
	SilencePrompt time.Duration
	SilenceEnd    time.Duration
	MaxConcurrent int
	USDToINR      float64

	PriceAudioIn, PriceAudioOut, PriceTextIn, PriceTextOut float64 // USD per million tokens
	PriceCheckerIn, PriceCheckerOut                        float64
	PriceTTSIn, PriceTTSOut                                float64
}

// Parse builds settings from any lookup. Load, in settings.go, says where they come from.
func Parse(get func(string) string) (Config, error) { return load(get) }

func load(get func(string) string) (Config, error) {
	var errs []error
	str := func(k, d string) string {
		if v := strings.TrimSpace(get(k)); v != "" {
			return v
		}
		return d
	}
	num := func(k string, d float64) float64 {
		v := strings.TrimSpace(get(k))
		if v == "" {
			return d
		}
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
			errs = append(errs, fmt.Errorf("%s must be a non-negative number, got %q", k, v))
			return d
		}
		return f
	}
	secs := func(k string, d float64) time.Duration { return time.Duration(num(k, d) * float64(time.Second)) }

	c := Config{
		Port: str("PORT", "8080"), Mode: str("APP_MODE", "fixture"),
		Project:          str("GOOGLE_CLOUD_PROJECT", ""),
		LiveModel:        str("GEMINI_LIVE_MODEL", "gemini-3.8-live"),
		LiveLocation:     str("GEMINI_LIVE_LOCATION", "asia-south1"),
		CheckerModel:     str("CHECKER_MODEL", "gemini-3.8-flash"),
		CheckerLocation:  str("CHECKER_LOCATION", "global"),
		VoiceName:        str("GEMINI_VOICE", "Kore"),
		TTSModel:         str("TTS_MODEL", "gemini-3.8-flash-lite-tts"),
		TTSLocation:      str("TTS_LOCATION", "global"),
		VoiceMode:        str("VOICE_MODE", "natural"),
		LogStore:         str("LOG_STORE", "local"),
		LogDir:           str("LOG_DIR", "./local-data"),
		LogBucket:        str("LOG_BUCKET", ""),
		LogPrefix:        str("LOG_PREFIX", "report-assist-logs/"),
		EvidenceSource:   str("EVIDENCE_SOURCE", "fixtures"),
		EvidenceBucket:   str("EVIDENCE_BUCKET", ""),
		EvidencePrefix:   str("EVIDENCE_PREFIX", "monitoring-sessions/"),
		EvidenceIndexKey: str("EVIDENCE_INDEX_KEY", "monitoring-sessions/monitoring-sessions.csv"),
		AccessCode:       str("ACCESS_CODE", ""),
		StaffCode:        str("STAFF_CODE", ""),
		JudgeCode:        str("JUDGE_CODE", ""),
		SessionSecret:    str("SESSION_SECRET", ""),

		AppBudgetUSD:  num("APP_BUDGET_USD", 5),
		CallBudgetUSD: num("CALL_BUDGET_USD", 1),
		CallWarnUSD:   num("CALL_WARN_USD", 0.80),
		CallCutUSD:    num("CALL_CUT_USD", 0.95),
		CallMax:       secs("CALL_MAX_SECONDS", 300),
		SilencePrompt: secs("SILENCE_PROMPT_SECONDS", 15),
		SilenceEnd:    secs("SILENCE_TIMEOUT_SECONDS", 30),
		MaxConcurrent: int(num("MAX_CONCURRENT_CALLS", 1)),
		USDToINR:      num("USD_TO_INR", 93),

		PriceAudioIn: num("PRICE_LIVE_AUDIO_IN", 3), PriceAudioOut: num("PRICE_LIVE_AUDIO_OUT", 12),
		PriceTextIn: num("PRICE_LIVE_TEXT_IN", 0.75), PriceTextOut: num("PRICE_LIVE_TEXT_OUT", 4.5),
		PriceCheckerIn: num("PRICE_CHECKER_IN", 0.75), PriceCheckerOut: num("PRICE_CHECKER_OUT", 3.75),
		PriceTTSIn: num("PRICE_TTS_IN", 0.50), PriceTTSOut: num("PRICE_TTS_OUT", 6),
	}
	if c.LogPrefix != "" && !strings.HasSuffix(c.LogPrefix, "/") {
		c.LogPrefix += "/"
	}
	check := func(ok bool, msg string) {
		if !ok {
			errs = append(errs, errors.New(msg))
		}
	}
	check(c.Mode == "fixture" || c.Mode == "live", "APP_MODE must be fixture or live")
	check(c.VoiceMode == "natural" || c.VoiceMode == "verified" || c.VoiceMode == "device", "VOICE_MODE must be natural, verified or device")
	check(c.LogStore == "local" || c.LogStore == "gcs", "LOG_STORE must be local or gcs")
	check(c.EvidenceSource == "fixtures" || c.EvidenceSource == "gcs", "EVIDENCE_SOURCE must be fixtures or gcs")
	check(c.Mode != "live" || c.Project != "", "GOOGLE_CLOUD_PROJECT is required when APP_MODE=live")
	check(c.LogStore != "gcs" || (c.LogBucket != "" && c.LogPrefix != ""), "LOG_BUCKET and LOG_PREFIX are required when LOG_STORE=gcs")
	check(c.EvidenceSource != "gcs" || c.EvidenceBucket != "", "EVIDENCE_BUCKET is required when EVIDENCE_SOURCE=gcs")
	check(c.AppBudgetUSD > 0, "APP_BUDGET_USD must be above 0")
	check(c.CallBudgetUSD > 0, "CALL_BUDGET_USD must be above 0")
	check(c.CallCutUSD > 0 && c.CallCutUSD <= c.CallBudgetUSD, "CALL_CUT_USD must be above 0 and not above CALL_BUDGET_USD")
	check(c.CallWarnUSD <= c.CallCutUSD, "CALL_WARN_USD must not be above CALL_CUT_USD")
	check(c.CallMax > 0, "CALL_MAX_SECONDS must be above 0")
	check(c.SilenceEnd > 0 && c.SilencePrompt < c.SilenceEnd, "SILENCE_PROMPT_SECONDS must be below SILENCE_TIMEOUT_SECONDS")
	check(c.MaxConcurrent >= 1, "MAX_CONCURRENT_CALLS must be at least 1")

	// On a hosted service the app is reachable from the internet, so weak defaults are refused.
	if get("K_SERVICE") != "" {
		check(len(c.AccessCode) >= 8 && len(c.StaffCode) >= 8, "ACCESS_CODE and STAFF_CODE (8+ characters) are required on a hosted service")
		check(c.AccessCode != c.StaffCode, "ACCESS_CODE and STAFF_CODE must differ")
		check(c.JudgeCode == "" || len(c.JudgeCode) >= 16, "JUDGE_CODE must be 16+ characters when set")
		check(c.JudgeCode == "" || (c.JudgeCode != c.AccessCode && c.JudgeCode != c.StaffCode), "JUDGE_CODE must differ from the other codes")
		check(c.LogStore == "gcs", "LOG_STORE must be gcs on a hosted service, otherwise records and spend are lost on restart")
	} else {
		if c.AccessCode == "" {
			c.AccessCode = "demo"
		}
		if c.StaffCode == "" {
			c.StaffCode = "staff"
		}
	}
	return c, errors.Join(errs...)
}
