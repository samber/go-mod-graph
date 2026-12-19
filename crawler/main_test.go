package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

var fullS3Env = map[string]string{
	envEndpoint: "s3.example.test", envAccessKeyID: "id", envSecretKey: "key",
	envDataBucket: "data-bkt", envRawBucket: "raw-bkt",
}

func TestOpenStoresLocalWhenOutGiven(t *testing.T) {
	dir := t.TempDir()
	data, raw, kind, err := openStores(dir, envOf(fullS3Env))
	require.NoError(t, err)
	assert.Equal(t, "local", kind, "-out wins over the S3 environment")
	assert.Equal(t, filepath.Join(dir, localDataDir), data.(*LocalStore).root)
	assert.Equal(t, filepath.Join(dir, localRawDir), raw.(*LocalStore).root)
}

func TestOpenStoresLocalDefaultWithoutS3Env(t *testing.T) {
	data, _, kind, err := openStores("", envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, "local", kind)
	assert.Equal(t, filepath.Join(defaultOutDir, localDataDir), data.(*LocalStore).root)
}

func TestOpenStoresS3WhenS3EnvComplete(t *testing.T) {
	data, raw, kind, err := openStores("", envOf(fullS3Env))
	require.NoError(t, err)
	assert.Equal(t, "s3", kind)
	assert.Equal(t, "data-bkt", data.(*S3Store).bucket)
	assert.Equal(t, "raw-bkt", raw.(*S3Store).bucket)
}

func TestOpenStoresPartialS3EnvIsAnErrorNotASilentLocalRun(t *testing.T) {
	partial := map[string]string{envEndpoint: fullS3Env[envEndpoint], envAccessKeyID: "id"}
	_, _, _, err := openStores("", envOf(partial))
	require.ErrorIs(t, err, errUsage)
	assert.Contains(t, err.Error(), envSecretKey)
	assert.Contains(t, err.Error(), envDataBucket)
	assert.NotContains(t, err.Error(), "id", "only variable names are reported")
}

func TestRunRejectsBadFlags(t *testing.T) {
	require.ErrorIs(t, run([]string{"-concurrency", "0"}, envOf(nil)), errUsage)
	require.ErrorIs(t, run([]string{"-max-new-versions", "-1"}, envOf(nil)), errUsage)
	require.Error(t, run([]string{"-nope"}, envOf(nil)))
}

func TestRunLocalEndToEnd(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	out := t.TempDir()
	err := run([]string{"-seeds", e.seedsFile, "-out", out, "-proxy", e.proxy.srv.URL, "-osv", e.osv.srv.URL, "-concurrency", "2", "-compare", ""}, envOf(nil))
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(out, localDataDir, "v1", "modules", "github.com", "example", "!root", "@index.json"))
	assert.FileExists(t, filepath.Join(out, localRawDir, "github.com", "example", "!root", "@v", "v1.0.0.mod"))
}

func TestOpenStoresS3OptionalSettings(t *testing.T) {
	env := map[string]string{envPathStyle: "true", envChecksumMode: checksumWhenSupported, envRegion: "eu-west-1"}
	for k, v := range fullS3Env {
		env[k] = v
	}
	_, _, kind, err := openStores("", envOf(env))
	require.NoError(t, err)
	assert.Equal(t, "s3", kind)

	for _, bad := range []map[string]string{{envPathStyle: "maybe"}, {envChecksumMode: "sometimes"}} {
		env := map[string]string{}
		for k, v := range fullS3Env {
			env[k] = v
		}
		for k, v := range bad {
			env[k] = v
		}
		_, _, _, err := openStores("", envOf(env))
		require.Error(t, err, bad)
	}
}

func TestEnvIntRejectsInvalidCaps(t *testing.T) {
	var bad error
	assert.Equal(t, 7, envInt(envOf(map[string]string{envMaxDepth: "7"}), envMaxDepth, &bad))
	require.NoError(t, bad)
	assert.Equal(t, 0, envInt(envOf(nil), envMaxDepth, &bad))
	require.NoError(t, bad)
	assert.Equal(t, 0, envInt(envOf(map[string]string{envMaxDepth: "-1"}), envMaxDepth, &bad))
	require.ErrorIs(t, bad, errUsage)
	require.ErrorIs(t, run([]string{"-seeds", "x"}, envOf(map[string]string{envMaxModules: "many"})), errUsage)
}
