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
		{name: "defaults", env: map[string]string{}, want: Config{Port: "8080", TrustedOrigins: defaults}},
		{
			name: "explicit values",
			env: map[string]string{
				"PORT": "9000", "TRUSTED_ORIGINS": " https://a.example , http://localhost:3000 ",
				"METRICS_USER": "u", "METRICS_PASSWORD": "p",
			},
			want: Config{
				Port: "9000", TrustedOrigins: []string{"https://a.example", "http://localhost:3000"},
				MetricsUser: "u", MetricsPassword: "p",
			},
		},
		{name: "blank port falls back", env: map[string]string{"PORT": "  "}, want: Config{Port: "8080", TrustedOrigins: defaults}},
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
