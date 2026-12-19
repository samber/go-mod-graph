package data

import (
	"cmp"
	"slices"

	"golang.org/x/mod/semver"
)

// AdvisoryInfo is what a page shows about one advisory.
type AdvisoryInfo struct {
	ID        string
	Aliases   []string
	Summary   string
	Published string
}

// Hit is one module version affected by an advisory.
type Hit struct {
	Module   string
	Version  string
	Advisory AdvisoryInfo
	// Fixed is the first fixed version of the matching range, "" when no fix exists.
	Fixed string
}

type advisoryRange struct {
	id         string
	introduced string
	fixed      string
}

// AdvisoryDB answers "which advisories affect module@version" from memory.
type AdvisoryDB struct {
	byModule map[string][]advisoryRange
	info     map[string]AdvisoryInfo
}

// NewAdvisoryDB indexes advisories.json by affected module.
func NewAdvisoryDB(f AdvisoriesFile) *AdvisoryDB {
	db := &AdvisoryDB{byModule: map[string][]advisoryRange{}, info: make(map[string]AdvisoryInfo, len(f.Advisories))}
	for id, a := range f.Advisories {
		db.info[id] = AdvisoryInfo{ID: id, Aliases: a.Aliases, Summary: a.Summary, Published: a.Published}
		for module, ranges := range a.Modules {
			for _, r := range ranges {
				db.byModule[module] = append(db.byModule[module], advisoryRange{id: id, introduced: r.Introduced, fixed: r.Fixed})
			}
		}
	}
	// Map iteration order is random: sort so every lookup answers in the same order.
	for _, rs := range db.byModule {
		slices.SortFunc(rs, func(a, b advisoryRange) int {
			return cmp.Or(cmp.Compare(a.id, b.id), semver.Compare(a.introduced, b.introduced), semver.Compare(a.fixed, b.fixed))
		})
	}
	return db
}

// Len returns the number of advisories.
func (db *AdvisoryDB) Len() int {
	if db == nil {
		return 0
	}
	return len(db.info)
}

// Affecting returns the advisories whose range covers module@version, sorted by ID. A version
// that is not valid semver cannot be placed in a range and matches nothing.
func (db *AdvisoryDB) Affecting(module, version string) []Hit {
	if db == nil || !semver.IsValid(version) {
		return nil
	}
	var hits []Hit
	seen := map[string]bool{}
	for _, r := range db.byModule[module] {
		if seen[r.id] || !covers(r, version) {
			continue
		}
		seen[r.id] = true
		hits = append(hits, Hit{Module: module, Version: version, Advisory: db.info[r.id], Fixed: r.fixed})
	}
	return hits
}

// covers reports introduced <= version < fixed. Introduced "0", "" and "v0.0.0" mean "since the
// first release": a pseudo-version such as v0.0.0-2020... sorts before v0.0.0 in semver, so it
// must not be compared against that bound. An empty fixed means the range is still open.
func covers(r advisoryRange, version string) bool {
	if !fromStart(r.introduced) && semver.Compare(version, r.introduced) < 0 {
		return false
	}
	return r.fixed == "" || semver.Compare(version, r.fixed) < 0
}

func fromStart(introduced string) bool {
	return introduced == "" || introduced == "0" || introduced == "v0.0.0"
}

// RetractionsFor finds the retraction covering module@version, if any.
func RetractionsFor(retractions map[string][]Retraction, module, version string) (Retraction, bool) {
	if !semver.IsValid(version) {
		return Retraction{}, false
	}
	for _, r := range retractions[module] {
		if semver.Compare(version, r.Low) >= 0 && semver.Compare(version, r.High) <= 0 {
			return r, true
		}
	}
	return Retraction{}, false
}
