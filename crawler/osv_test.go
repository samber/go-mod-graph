package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeOSV serves /v1/querybatch from a vulnerability table and /v1/vulns/<id>.
type fakeOSV struct {
	mu        sync.Mutex
	srv       *httptest.Server
	byQuery   map[string][]string // "module@version-without-v" -> vuln IDs
	vulns     map[string]string   // id -> JSON body
	queries   []osvQuery
	batchSize []int
	batchHook func(w http.ResponseWriter, r *http.Request) bool // true = handled
	vulnCode  map[string]int
}

func newFakeOSV(t *testing.T) *fakeOSV {
	t.Helper()
	f := &fakeOSV{byQuery: map[string][]string{}, vulns: map[string]string{}, vulnCode: map[string]int{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOSV) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/v1/querybatch" {
		if f.batchHook != nil && f.batchHook(w, r) {
			return
		}
		var req struct {
			Queries []osvQuery `json:"queries"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.batchSize = append(f.batchSize, len(req.Queries))
		f.queries = append(f.queries, req.Queries...)
		f.mu.Unlock()
		results := make([]map[string]any, len(req.Queries))
		for i, q := range req.Queries {
			ids := f.byQuery[q.Package.Name+"@"+q.Version]
			res := map[string]any{}
			if len(ids) > 0 {
				var vs []map[string]string
				for _, id := range ids {
					vs = append(vs, map[string]string{"id": id})
				}
				res["vulns"] = vs
			}
			results[i] = res
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/v1/vulns/")
	if code, ok := f.vulnCode[id]; ok {
		http.Error(w, "x", code)
		return
	}
	body, ok := f.vulns[id]
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write([]byte(body))
}

func vulnJSON(id, mod, fixed string, aliases ...string) string {
	a, _ := json.Marshal(aliases)
	return fmt.Sprintf(`{"id":%q,"summary":"summary of %s","aliases":%s,"affected":[`+
		`{"package":{"name":"other/mod","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"9.9.9"}]}]},`+
		`{"package":{"name":%q,"ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":%q},{"fixed":"7.7.7"}]}]}]}`,
		id, id, a, mod, fixed)
}

func newTestOSV(f *fakeOSV) *OSV { return NewOSV(f.srv.URL, testHTTP) }

func TestOSVQueryBatchStripsVPrefixAndAligns(t *testing.T) {
	f := newFakeOSV(t)
	f.byQuery["example.com/a@1.0.0"] = []string{"GO-2", "GO-1"}
	got, err := newTestOSV(f).QueryBatch(context.Background(), []pair{{"example.com/a", "v1.0.0"}, {"example.com/b", "v2.0.0+incompatible"}})
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"GO-1", "GO-2"}, nil}, got)
	assert.Equal(t, "1.0.0", f.queries[0].Version)
	assert.Equal(t, "Go", f.queries[0].Package.Ecosystem)
	assert.Equal(t, "2.0.0+incompatible", f.queries[1].Version)
}

func TestOSVQueryBatchChunksAtLimit(t *testing.T) {
	f := newFakeOSV(t)
	pairs := make([]pair, osvBatchLimit+1)
	for i := range pairs {
		pairs[i] = pair{"example.com/m", fmt.Sprintf("v1.0.%d", i)}
	}
	got, err := newTestOSV(f).QueryBatch(context.Background(), pairs)
	require.NoError(t, err)
	assert.Len(t, got, osvBatchLimit+1)
	assert.Equal(t, []int{osvBatchLimit, 1}, f.batchSize)
}

func TestOSVQueryBatchEmptyInputNoRequest(t *testing.T) {
	f := newFakeOSV(t)
	got, err := newTestOSV(f).QueryBatch(context.Background(), nil)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Empty(t, f.batchSize)
}

func TestOSVQueryBatchFollowsPagination(t *testing.T) {
	f := newFakeOSV(t)
	f.batchHook = func(w http.ResponseWriter, r *http.Request) bool {
		var req struct {
			Queries []osvQuery `json:"queries"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		res := make([]map[string]any, len(req.Queries))
		for i, q := range req.Queries {
			switch q.PageToken {
			case "":
				res[i] = map[string]any{"vulns": []map[string]string{{"id": "GO-1"}}, "next_page_token": "p2"}
			case "p2":
				res[i] = map[string]any{"vulns": []map[string]string{{"id": "GO-2"}}}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": res})
		return true
	}
	got, err := newTestOSV(f).QueryBatch(context.Background(), []pair{{"example.com/a", "v1.0.0"}})
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"GO-1", "GO-2"}}, got)
}

func TestOSVQueryBatchEndlessPaginationStops(t *testing.T) {
	f := newFakeOSV(t)
	f.batchHook = func(w http.ResponseWriter, r *http.Request) bool {
		_, _ = w.Write([]byte(`{"results":[{"next_page_token":"again"}]}`))
		return true
	}
	_, err := newTestOSV(f).QueryBatch(context.Background(), []pair{{"example.com/a", "v1.0.0"}})
	assert.ErrorIs(t, err, ErrMalformed)
}

func TestOSVQueryBatchErrors(t *testing.T) {
	tests := map[string]func(w http.ResponseWriter, r *http.Request) bool{
		"malformed body": func(w http.ResponseWriter, r *http.Request) bool {
			_, _ = w.Write([]byte("<html>"))
			return true
		},
		"result count mismatch": func(w http.ResponseWriter, r *http.Request) bool {
			_, _ = w.Write([]byte(`{"results":[]}`))
			return true
		},
		"server error": func(w http.ResponseWriter, r *http.Request) bool {
			http.Error(w, "boom", http.StatusInternalServerError)
			return true
		},
		"bad request": func(w http.ResponseWriter, r *http.Request) bool {
			http.Error(w, "bad", http.StatusBadRequest)
			return true
		},
	}
	for name, hook := range tests {
		t.Run(name, func(t *testing.T) {
			f := newFakeOSV(t)
			f.batchHook = hook
			_, err := newTestOSV(f).QueryBatch(context.Background(), []pair{{"example.com/a", "v1.0.0"}})
			require.Error(t, err)
		})
	}
}

func TestOSV429ThenSuccess(t *testing.T) {
	f := newFakeOSV(t)
	calls := 0
	f.batchHook = func(w http.ResponseWriter, r *http.Request) bool {
		calls++
		if calls == 1 {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return true
		}
		_, _ = w.Write([]byte(`{"results":[{}]}`))
		return true
	}
	got, err := newTestOSV(f).QueryBatch(context.Background(), []pair{{"example.com/a", "v1.0.0"}})
	require.NoError(t, err)
	assert.Len(t, got, 1)
	assert.Equal(t, 2, calls)
}

func TestOSVQueryBatchConnectionRefused(t *testing.T) {
	f := newFakeOSV(t)
	o := newTestOSV(f)
	f.srv.Close()
	_, err := o.QueryBatch(context.Background(), []pair{{"example.com/a", "v1.0.0"}})
	require.Error(t, err)
}

func TestOSVVulnFixedFor(t *testing.T) {
	f := newFakeOSV(t)
	f.vulns["GO-1"] = vulnJSON("GO-1", "example.com/a", "1.9.1", "CVE-2024-1")
	v, err := newTestOSV(f).Vuln(context.Background(), "GO-1")
	require.NoError(t, err)
	assert.Equal(t, "v1.9.1", v.fixedFor("example.com/a"), "first fixed event of this module only")
	assert.Equal(t, "v9.9.9", v.fixedFor("other/mod"))
	assert.Equal(t, "", v.fixedFor("unrelated/mod"))
}

func TestOSVVulnErrors(t *testing.T) {
	f := newFakeOSV(t)
	f.vulns["BAD"] = "not json"
	_, err := newTestOSV(f).Vuln(context.Background(), "BAD")
	assert.ErrorIs(t, err, ErrMalformed)
	_, err = newTestOSV(f).Vuln(context.Background(), "MISSING")
	assert.ErrorIs(t, err, ErrNotFound)
}
