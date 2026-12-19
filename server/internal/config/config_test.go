package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoad(t *testing.T) {
	defaults := []string{DefaultProductionOrigin, DefaultDevOrigin}
	tests := []struct {
		name    string
		env     map[string]string
		want    Config
		wantErr bool
	}{
		{name: "defaults", env: map[string]string{}, want: Config{Port: "8080", TrustedOrigins: defaults, DataBaseURL: DefaultDataBaseURL, SSRMaxInflight: DefaultSSRMaxInflight}},
		{
			name: "explicit values",
			env: map[string]string{
				"PORT": "9000", "TRUSTED_ORIGINS": " https://a.example , http://localhost:3000 ",
				"METRICS_USER": "u", "METRICS_PASSWORD": "p",
			},
			want: Config{
				Port: "9000", TrustedOrigins: []string{"https://a.example", "http://localhost:3000"},
				MetricsUser: "u", MetricsPassword: "p", DataBaseURL: DefaultDataBaseURL, SSRMaxInflight: DefaultSSRMaxInflight,
			},
		},
		{name: "blank port falls back", env: map[string]string{"PORT": "  "}, want: Config{Port: "8080", TrustedOrigins: defaults, DataBaseURL: DefaultDataBaseURL, SSRMaxInflight: DefaultSSRMaxInflight}},
		{
			name: "data settings",
			env:  map[string]string{"DATA_BASE_URL": "https://data.example/v1", "DATA_DIR": " /tmp/out ", "RELOAD_TOKEN": "s3cret"},
			want: Config{Port: "8080", TrustedOrigins: defaults, DataBaseURL: "https://data.example/v1/", DataDir: "/tmp/out", ReloadToken: "s3cret", SSRMaxInflight: DefaultSSRMaxInflight},
		},
		{
			name: "loopback http data url allowed",
			env:  map[string]string{"DATA_BASE_URL": "http://127.0.0.1:9000/v1/"},
			want: Config{Port: "8080", TrustedOrigins: defaults, DataBaseURL: "http://127.0.0.1:9000/v1/", SSRMaxInflight: DefaultSSRMaxInflight},
		},
		{name: "ssr limit", env: map[string]string{"SSR_MAX_INFLIGHT": " 8 "}, want: Config{Port: "8080", TrustedOrigins: defaults, DataBaseURL: DefaultDataBaseURL, SSRMaxInflight: 8}},
		{name: "ssr limit zero refused", env: map[string]string{"SSR_MAX_INFLIGHT": "0"}, wantErr: true},
		{name: "ssr limit negative refused", env: map[string]string{"SSR_MAX_INFLIGHT": "-3"}, wantErr: true},
		{name: "ssr limit not a number refused", env: map[string]string{"SSR_MAX_INFLIGHT": "many"}, wantErr: true},
		{name: "plain http data url refused", env: map[string]string{"DATA_BASE_URL": "http://data.example/v1/"}, wantErr: true},
		{name: "data url without host refused", env: map[string]string{"DATA_BASE_URL": "https:///v1/"}, wantErr: true},
		{name: "data url with credentials refused", env: map[string]string{"DATA_BASE_URL": "https://u:p@data.example/v1/"}, wantErr: true},
		{name: "data url with query refused", env: map[string]string{"DATA_BASE_URL": "https://data.example/v1/?x=1"}, wantErr: true},
		{name: "only separators refused", env: map[string]string{"TRUSTED_ORIGINS": " , ,"}, wantErr: true},
		{name: "wildcard origin refused", env: map[string]string{"TRUSTED_ORIGINS": "*"}, wantErr: true},
		{name: "origin with path refused", env: map[string]string{"TRUSTED_ORIGINS": "https://a.example/x"}, wantErr: true},
		{name: "origin without scheme refused", env: map[string]string{"TRUSTED_ORIGINS": "a.example"}, wantErr: true},
		{name: "origin with credentials refused", env: map[string]string{"TRUSTED_ORIGINS": "https://u:p@a.example"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Load(env(tt.env))
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
