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
	envBucket: "bkt",
}

const testAPIURL = "https://api.example.test/v1/"

func TestOpenStoreRejectsBadAPIURL(t *testing.T) {
	for _, bad := range []string{"http://api.example.test/v1/", "ftp://x/v1/", "https://u:p@x/v1/", "https://x/v1/?q=1", "", "://"} {
		_, _, err := openStore("", bad, envOf(fullS3Env))
		require.ErrorIs(t, err, errUsage, bad)
	}
	for _, ok := range []string{"http://localhost:8080/v1/", "http://127.0.0.1:1/v1", "https://api.example.test/v1"} {
		_, _, err := openStore("", ok, envOf(fullS3Env))
		require.NoError(t, err, ok)
	}
}

func TestOpenStoreLocalIgnoresAPIURL(t *testing.T) {
	store, kind, err := openStore(t.TempDir(), "not a url", envOf(fullS3Env))
	require.NoError(t, err, "local mode does no HTTP, so the API URL is never validated")
	assert.Equal(t, "local", kind)
	assert.IsType(t, &LocalStore{}, store)
}

func TestAPIURLFlagDefaultsFromEnv(t *testing.T) {
	err := run([]string{"-seeds", "/nonexistent-seeds"}, envOf(map[string]string{envAPIURL: "http://127.0.0.1:1/v1/", envEndpoint: "s3.example.test", envAccessKeyID: "i", envSecretKey: "k", envBucket: "b"}))
	require.Error(t, err)
	require.NotErrorIs(t, err, errUsage, "a valid CRAWLER_API_URL is accepted")
	err = run([]string{"-seeds", "x"}, envOf(map[string]string{envAPIURL: "http://evil.example/v1/", envEndpoint: "s3.example.test", envAccessKeyID: "i", envSecretKey: "k", envBucket: "b"}))
	require.ErrorIs(t, err, errUsage)
	err = run([]string{"-seeds", "x", "-api-url", "http://evil.example/v1/"}, envOf(map[string]string{envEndpoint: "s3.example.test", envAccessKeyID: "i", envSecretKey: "k", envBucket: "b"}))
	require.ErrorIs(t, err, errUsage, "the flag overrides the default")
}

func TestOpenStoresLocalWhenOutGiven(t *testing.T) {
	dir := t.TempDir()
	store, kind, err := openStore(dir, testAPIURL, envOf(fullS3Env))
	require.NoError(t, err)
	assert.Equal(t, "local", kind, "-out wins over the S3 environment")
	assert.Equal(t, filepath.Join(dir, localDataDir), store.(*LocalStore).root)
}

func TestOpenStoresLocalDefaultWithoutS3Env(t *testing.T) {
	store, kind, err := openStore("", testAPIURL, envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, "local", kind)
	assert.Equal(t, filepath.Join(defaultOutDir, localDataDir), store.(*LocalStore).root)
}

func TestOpenStoresS3WhenS3EnvComplete(t *testing.T) {
	store, kind, err := openStore("", testAPIURL, envOf(fullS3Env))
	require.NoError(t, err)
	assert.Equal(t, "s3", kind)
	split := store.(splitStore)
	assert.Equal(t, "bkt", split.Writer.(*S3Store).bucket)
	assert.IsType(t, &HTTPReader{}, split.Reader, "reads never use the S3 API")
}

func TestOpenStoresPartialS3EnvIsAnErrorNotASilentLocalRun(t *testing.T) {
	partial := map[string]string{envEndpoint: fullS3Env[envEndpoint], envAccessKeyID: "id"}
	_, _, err := openStore("", testAPIURL, envOf(partial))
	require.ErrorIs(t, err, errUsage)
	assert.Contains(t, err.Error(), envSecretKey)
	assert.Contains(t, err.Error(), envBucket)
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
	assert.FileExists(t, filepath.Join(out, localDataDir, "v1", "modules", "github.com", "example", "!root", "@v", "v1.0.0.mod"))
}

func TestOpenStoresS3OptionalSettings(t *testing.T) {
	env := map[string]string{envPathStyle: "true", envChecksumMode: checksumWhenSupported, envRegion: "eu-west-1"}
	for k, v := range fullS3Env {
		env[k] = v
	}
	_, kind, err := openStore("", testAPIURL, envOf(env))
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
		_, _, err := openStore("", testAPIURL, envOf(env))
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
