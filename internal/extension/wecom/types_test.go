package wecom

import (
	"testing"
)

func TestUserNormalizedStatus(t *testing.T) {
	cases := []struct {
		status int
		want   string
	}{
		{1, "active"},
		{0, "disabled"},
		{2, "disabled"}, // any non-1 is disabled (AC-04)
		{-1, "disabled"},
	}
	for _, tc := range cases {
		u := User{Status: tc.status}
		if got := u.NormalizedStatus(); got != tc.want {
			t.Errorf("status %d: got %q want %q", tc.status, got, tc.want)
		}
	}
}

func TestConfigEffectiveAPIBase(t *testing.T) {
	if got := (Config{}).EffectiveAPIBase(); got != "https://qyapi.weixin.qq.com" {
		t.Errorf("default base: got %q", got)
	}
	if got := (Config{APIBase: "https://internal.example.com"}).EffectiveAPIBase(); got != "https://internal.example.com" {
		t.Errorf("custom base: got %q", got)
	}
}
