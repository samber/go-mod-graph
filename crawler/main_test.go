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

var fullB2Env = map[string]string{
	envEndpoint: "s3.us-west-004.backblazeb2.com", envKeyID: "id", envAppKey: "key",
	envDataBkt: "data-bkt", envRawBucket: "raw-bkt",
}

func TestOpenStoresLocalWhenOutGiven(t *testing.T) {
	dir := t.TempDir()
	data, raw, kind, err := openStores(dir, envOf(fullB2Env))
	require.NoError(t, err)
	assert.Equal(t, "local", kind, "-out wins over the B2 environment")
	assert.Equal(t, filepath.Join(dir, localDataDir), data.(*LocalStore).root)
	assert.Equal(t, filepath.Join(dir, localRawDir), raw.(*LocalStore).root)
}

func TestOpenStoresLocalDefaultWithoutB2Env(t *testing.T) {
	data, _, kind, err := openStores("", envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, "local", kind)
	assert.Equal(t, filepath.Join(defaultOutDir, localDataDir), data.(*LocalStore).root)
}

func TestOpenStoresS3WhenB2EnvComplete(t *testing.T) {
	data, raw, kind, err := openStores("", envOf(fullB2Env))
	require.NoError(t, err)
	assert.Equal(t, "s3", kind)
	assert.Equal(t, "data-bkt", data.(*S3Store).bucket)
	assert.Equal(t, "raw-bkt", raw.(*S3Store).bucket)
}

func TestOpenStoresPartialB2EnvIsAnErrorNotASilentLocalRun(t *testing.T) {
	partial := map[string]string{envEndpoint: fullB2Env[envEndpoint], envKeyID: "id"}
	_, _, _, err := openStores("", envOf(partial))
	require.ErrorIs(t, err, errUsage)
	assert.Contains(t, err.Error(), envAppKey)
	assert.Contains(t, err.Error(), envDataBkt)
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
	err := run([]string{"-seeds", e.seedsFile, "-out", out, "-proxy", e.proxy.srv.URL, "-osv", e.osv.srv.URL, "-concurrency", "2"}, envOf(nil))
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(out, localDataDir, "v1", "modules", "github.com", "example", "!root", "@index.json"))
	assert.FileExists(t, filepath.Join(out, localRawDir, "github.com", "example", "!root", "@v", "v1.0.0.mod"))
}
