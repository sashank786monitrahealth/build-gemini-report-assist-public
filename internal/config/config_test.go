package config

import "testing"

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestDefaults(t *testing.T) {
	c, err := load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.AppBudgetUSD != 5 || c.CallCutUSD != 0.95 || c.SilenceEnd.Seconds() != 30 || c.CallMax.Seconds() != 300 {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestInvalidSettingsRefused(t *testing.T) {
	for _, m := range []map[string]string{
		{"APP_BUDGET_USD": "-1"},
		{"APP_BUDGET_USD": "abc"},
		{"APP_BUDGET_USD": "NaN"},
		{"CALL_CUT_USD": "2"},
		{"SILENCE_PROMPT_SECONDS": "35"},
		{"K_SERVICE": "x", "ACCESS_CODE": "access-code", "STAFF_CODE": "staff-code", "LOG_STORE": "gcs", "JUDGE_CODE": "short"},
		{"APP_MODE": "live"},
		{"K_SERVICE": "x"},
	} {
		if _, err := load(env(m)); err == nil {
			t.Errorf("expected error for %v", m)
		}
	}
}

func TestAppLimitConfigurable(t *testing.T) {
	c, err := load(env(map[string]string{"APP_BUDGET_USD": "8"}))
	if err != nil || c.AppBudgetUSD != 8 {
		t.Fatal(c.AppBudgetUSD, err)
	}
}
