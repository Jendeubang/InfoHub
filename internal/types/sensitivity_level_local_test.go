package types

import "testing"

func TestIsLocalModelIncludesSelfHostedLoopback(t *testing.T) {
	cases := []struct {
		name string
		m    *Model
		want bool
	}{
		{"nil", nil, false},
		{"ollama local", &Model{Source: ModelSourceLocal}, true},
		{"host.docker.internal embed", &Model{Source: ModelSourceRemote, Parameters: ModelParameters{BaseURL: "http://host.docker.internal:11435/v1"}}, true},
		{"127.0.0.1 embed", &Model{Source: ModelSourceRemote, Parameters: ModelParameters{BaseURL: "http://127.0.0.1:11435/v1"}}, true},
		{"localhost embed", &Model{Source: ModelSourceRemote, Parameters: ModelParameters{BaseURL: "http://localhost:11435/v1"}}, true},
		{"ipv6 loopback", &Model{Source: ModelSourceRemote, Parameters: ModelParameters{BaseURL: "http://[::1]:11435/v1"}}, true},
		{"dashscope cloud", &Model{Source: ModelSourceRemote, Parameters: ModelParameters{BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1"}}, false},
		{"spoofed suffix", &Model{Source: ModelSourceRemote, Parameters: ModelParameters{BaseURL: "https://host.docker.internal.evil.com/v1"}}, false},
		{"empty remote", &Model{Source: ModelSourceRemote}, false},
	}
	for _, tc := range cases {
		if got := IsLocalModel(tc.m); got != tc.want {
			t.Errorf("%s: IsLocalModel()=%v, want %v", tc.name, got, tc.want)
		}
	}
}
