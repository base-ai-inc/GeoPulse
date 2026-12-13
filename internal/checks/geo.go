package checks

import (
	"sort"
	"strings"
)

// RegionRestriction mirrors contentDetails.regionRestriction. A nil Allowed
// means "no allow-list"; a non-nil empty Allowed means blocked everywhere.
type RegionRestriction struct {
	Allowed []string `json:"allowed"`
	Blocked []string `json:"blocked"`
}

type CountryStatus struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	Available bool   `json:"available"`
}

// GeoMatrix turns a regionRestriction into a per-country availability table
// covering every ISO-3166 country (plus any unknown codes YouTube returns).
// No network calls are needed.
func GeoMatrix(rr *RegionRestriction) []CountryStatus {
	allowed := toSet(rr, true)
	blocked := toSet(rr, false)

	codes := make([]string, 0, len(Countries))
	seen := map[string]bool{}
	for _, c := range Countries {
		codes = append(codes, c.Code)
		seen[c.Code] = true
	}
	for _, set := range []map[string]bool{allowed, blocked} {
		for c := range set {
			if !seen[c] {
				codes = append(codes, c)
				seen[c] = true
			}
		}
	}
	sort.Strings(codes)

	out := make([]CountryStatus, 0, len(codes))
	for _, c := range codes {
		ok := !blocked[c]
		if allowed != nil && !allowed[c] {
			ok = false
		}
		out = append(out, CountryStatus{Code: c, Name: CountryName(c), Available: ok})
	}
	return out
}

// BlockedCountries returns the ISO codes where the video is unavailable.
func BlockedCountries(rr *RegionRestriction) []string {
	if rr == nil {
		return nil
	}
	var out []string
	for _, c := range GeoMatrix(rr) {
		if !c.Available {
			out = append(out, c.Code)
		}
	}
	return out
}

// toSet returns nil when the list is absent (allowed) so "no allow-list" and
// "empty allow-list" stay distinct.
func toSet(rr *RegionRestriction, allowed bool) map[string]bool {
	if rr == nil {
		return nil
	}
	list := rr.Blocked
	if allowed {
		if rr.Allowed == nil {
			return nil
		}
		list = rr.Allowed
	}
	set := make(map[string]bool, len(list))
	for _, c := range list {
		set[strings.ToUpper(strings.TrimSpace(c))] = true
	}
	return set
}
