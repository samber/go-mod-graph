package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/module"
)

// memSource is an in-memory ModSource. A missing entry yields a 404.
type memSource struct {
	mods map[pair]*GoMod
	errs map[pair]error
}

func newMemSource() *memSource {
	return &memSource{mods: map[pair]*GoMod{}, errs: map[pair]error{}}
}

// add registers path@ver with requirements "path@version".
func (m *memSource) add(path, ver string, reqs ...string) *memSource {
	gm := &GoMod{GoVersion: "1.21"}
	for _, r := range reqs {
		var p, v string
		for i := len(r) - 1; i >= 0; i-- {
			if r[i] == '@' {
				p, v = r[:i], r[i+1:]
				break
			}
		}
		gm.Requires = append(gm.Requires, module.Version{Path: p, Version: v})
	}
	m.mods[pair{path, ver}] = gm
	return m
}

func (m *memSource) GoMod(_ context.Context, path, ver string) (*GoMod, error) {
	if err, ok := m.errs[pair{path, ver}]; ok {
		return nil, err
	}
	if gm, ok := m.mods[pair{path, ver}]; ok {
		return gm, nil
	}
	return nil, fmt.Errorf("fetch: %w", &StatusError{Code: 404, URL: path})
}

func nodeMap(g *Graph) map[string]string {
	out := map[string]string{}
	for _, n := range g.Nodes {
		out[n[0]] = n[1]
	}
	return out
}

func edgeNames(g *Graph) []string {
	var out []string
	for _, e := range g.Edges {
		out = append(out, g.Nodes[e[0]][0]+"->"+g.Nodes[e[1]][0])
	}
	return out
}

func TestResolveDiamondSelectsMax(t *testing.T) {
	src := newMemSource().
		add("r", "v1.0.0", "a@v1.0.0", "b@v1.0.0").
		add("a", "v1.0.0", "c@v1.0.0").
		add("b", "v1.0.0", "c@v1.2.0").
		add("c", "v1.0.0").
		add("c", "v1.2.0")
	g, err := Resolve(context.Background(), src, "r", "v1.0.0")
	require.NoError(t, err)
	assert.Equal(t, "v1.2.0", nodeMap(g)["c"])
	assert.Equal(t, [2]string{"r", "v1.0.0"}, g.Nodes[0])
	assert.Equal(t, []string{"r->a", "r->b", "a->c", "b->c"}, edgeNames(g))
	assert.Equal(t, "1.21", g.Go)
	assert.Empty(t, g.Errors)
}

func TestResolveVersionBumpRewalk(t *testing.T) {
	// a@1 needs d, but b bumps a to v2 which needs e instead. Unpruned MVS still
	// walks a@1 (d stays in the build list) while edges follow the selected a@2.
	src := newMemSource().
		add("r", "v1.0.0", "a@v1.0.0", "b@v1.0.0").
		add("a", "v1.0.0", "d@v1.0.0").
		add("b", "v1.0.0", "a@v2.0.0").
		add("a", "v2.0.0", "e@v1.0.0").
		add("d", "v1.0.0").
		add("e", "v1.0.0")
	g, err := Resolve(context.Background(), src, "r", "v1.0.0")
	require.NoError(t, err)
	nodes := nodeMap(g)
	assert.Equal(t, "v2.0.0", nodes["a"])
	assert.Contains(t, nodes, "d")
	assert.Contains(t, nodes, "e")
	assert.ElementsMatch(t, []string{"r->a", "r->b", "b->a", "a->e"}, edgeNames(g))
}

func TestResolveBumpDiscoveredLate(t *testing.T) {
	// The higher version of x is discovered two levels deep; its own requirements must be walked.
	src := newMemSource().
		add("r", "v1.0.0", "x@v1.0.0", "p@v1.0.0").
		add("x", "v1.0.0").
		add("p", "v1.0.0", "q@v1.0.0").
		add("q", "v1.0.0", "x@v1.5.0").
		add("x", "v1.5.0", "y@v1.0.0").
		add("y", "v1.0.0")
	g, err := Resolve(context.Background(), src, "r", "v1.0.0")
	require.NoError(t, err)
	assert.Equal(t, "v1.5.0", nodeMap(g)["x"])
	assert.Contains(t, edgeNames(g), "x->y")
}

func TestResolveRootVersionFixed(t *testing.T) {
	src := newMemSource().
		add("r", "v1.0.0", "a@v1.0.0").
		add("a", "v1.0.0", "r@v9.9.9")
	g, err := Resolve(context.Background(), src, "r", "v1.0.0")
	require.NoError(t, err)
	assert.Equal(t, [2]string{"r", "v1.0.0"}, g.Nodes[0])
	assert.Len(t, g.Nodes, 2)
	assert.Contains(t, edgeNames(g), "a->r")
	assert.Empty(t, g.Errors, "v9.9.9 of the root must never be fetched")
}

func TestResolveCycle(t *testing.T) {
	src := newMemSource().
		add("r", "v1.0.0", "a@v1.0.0").
		add("a", "v1.0.0", "b@v1.0.0").
		add("b", "v1.0.0", "a@v1.0.0")
	g, err := Resolve(context.Background(), src, "r", "v1.0.0")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"r->a", "a->b", "b->a"}, edgeNames(g))
}

func TestResolveSelfRequirementNoSelfEdge(t *testing.T) {
	src := newMemSource().add("r", "v1.0.0", "a@v1.0.0").add("a", "v1.0.0", "a@v1.0.0")
	g, err := Resolve(context.Background(), src, "r", "v1.0.0")
	require.NoError(t, err)
	assert.Equal(t, []string{"r->a"}, edgeNames(g))
}

func TestResolveMissingGoModRecorded(t *testing.T) {
	for _, code := range []int{404, 410} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			src := newMemSource().add("r", "v1.0.0", "gone@v1.0.0", "ok@v1.0.0").add("ok", "v1.0.0")
			src.errs[pair{"gone", "v1.0.0"}] = fmt.Errorf("go.mod: %w", &StatusError{Code: code})
			g, err := Resolve(context.Background(), src, "r", "v1.0.0")
			require.NoError(t, err)
			assert.Equal(t, [][3]string{{"gone", "v1.0.0", fmt.Sprint(code)}}, g.Errors)
			assert.Contains(t, nodeMap(g), "gone", "module stays a node even without go.mod")
			assert.NotContains(t, edgeNames(g), "gone->ok")
		})
	}
}

func TestResolveMalformedGoModRecorded(t *testing.T) {
	src := newMemSource().add("r", "v1.0.0", "bad@v1.0.0")
	src.errs[pair{"bad", "v1.0.0"}] = fmt.Errorf("parse: %w", ErrMalformed)
	g, err := Resolve(context.Background(), src, "r", "v1.0.0")
	require.NoError(t, err)
	assert.Equal(t, [][3]string{{"bad", "v1.0.0", "malformed"}}, g.Errors)
}

func TestResolveRootGoModMissing(t *testing.T) {
	g, err := Resolve(context.Background(), newMemSource(), "r", "v1.0.0")
	require.NoError(t, err)
	assert.Equal(t, [][2]string{{"r", "v1.0.0"}}, g.Nodes)
	assert.Equal(t, [][3]string{{"r", "v1.0.0", "404"}}, g.Errors)
	assert.Equal(t, "", g.Go)
}

func TestResolveTransientErrorAborts(t *testing.T) {
	src := newMemSource().add("r", "v1.0.0", "a@v1.0.0")
	src.errs[pair{"a", "v1.0.0"}] = fmt.Errorf("after 5 attempts: %w", &StatusError{Code: 500})
	_, err := Resolve(context.Background(), src, "r", "v1.0.0")
	require.Error(t, err)
	var se *StatusError
	assert.True(t, errors.As(err, &se))
	assert.Equal(t, 500, se.Code)
}

func TestResolvePseudoVersionsAndPrereleases(t *testing.T) {
	older := "v0.0.0-20200101000000-aaaaaaaaaaaa"
	newer := "v0.0.0-20210101000000-bbbbbbbbbbbb"
	tests := []struct {
		name string
		a, b string
		want string
	}{
		{"newer pseudo wins", older, newer, newer},
		{"release beats pseudo", newer, "v1.0.0", "v1.0.0"},
		{"release beats its prerelease", "v1.0.0-rc.1", "v1.0.0", "v1.0.0"},
		{"prerelease beats older release", "v1.0.0", "v1.1.0-beta.1", "v1.1.0-beta.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := newMemSource().
				add("r", "v1.0.0", "x@"+tt.a, "y@v1.0.0").
				add("y", "v1.0.0", "x@"+tt.b).
				add("x", tt.a).add("x", tt.b)
			g, err := Resolve(context.Background(), src, "r", "v1.0.0")
			require.NoError(t, err)
			assert.Equal(t, tt.want, nodeMap(g)["x"])
		})
	}
}

func TestResolveIncompatible(t *testing.T) {
	src := newMemSource().
		add("r", "v1.0.0", "x@v2.0.0+incompatible", "y@v1.0.0").
		add("y", "v1.0.0", "x@v1.9.0").
		add("x", "v2.0.0+incompatible").add("x", "v1.9.0")
	g, err := Resolve(context.Background(), src, "r", "v1.0.0")
	require.NoError(t, err)
	assert.Equal(t, "v2.0.0+incompatible", nodeMap(g)["x"])
}

func TestHigherTieIsDeterministic(t *testing.T) {
	// semver ignores build metadata, so these compare equal; the tie-break must not depend on order.
	a, b := "v2.0.0", "v2.0.0+incompatible"
	assert.NotEqual(t, higher(a, b), higher(b, a))
}

func TestGraphJSONShape(t *testing.T) {
	src := newMemSource().add("r", "v1.0.0")
	g, err := Resolve(context.Background(), src, "r", "v1.0.0")
	require.NoError(t, err)
	data, err := json.Marshal(g)
	require.NoError(t, err)
	assert.Equal(t, `{"v":1,"go":"1.21","nodes":[["r","v1.0.0"]],"edges":[]}`, string(data))

	src.add("r", "v1.0.0", "gone@v1.0.0")
	g, err = Resolve(context.Background(), src, "r", "v1.0.0")
	require.NoError(t, err)
	data, err = json.Marshal(g)
	require.NoError(t, err)
	assert.Equal(t, `{"v":1,"go":"1.21","nodes":[["r","v1.0.0"],["gone","v1.0.0"]],"edges":[[0,1]],"errors":[["gone","v1.0.0","404"]]}`, string(data))
}

func TestResolveDeterministicNodeOrder(t *testing.T) {
	src := newMemSource().add("r", "v1.0.0", "z@v1.0.0", "m@v1.0.0", "a@v1.0.0").
		add("z", "v1.0.0").add("m", "v1.0.0").add("a", "v1.0.0")
	for range 20 {
		g, err := Resolve(context.Background(), src, "r", "v1.0.0")
		require.NoError(t, err)
		assert.Equal(t, [][2]string{{"r", "v1.0.0"}, {"a", "v1.0.0"}, {"m", "v1.0.0"}, {"z", "v1.0.0"}}, g.Nodes)
	}
}
