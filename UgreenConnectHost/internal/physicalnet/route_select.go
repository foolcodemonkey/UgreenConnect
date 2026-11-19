package physicalnet

import (
	"errors"
	"sort"
)

type routeCandidate struct {
	interfaceIndex uint32
	metric         uint64
	virtual        bool
}

func selectPhysicalRoute(candidates []routeCandidate) (routeCandidate, error) {
	physical := make([]routeCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.interfaceIndex == 0 || candidate.virtual {
			continue
		}
		physical = append(physical, candidate)
	}
	if len(physical) == 0 {
		return routeCandidate{}, errors.New("no physical default route available")
	}
	sort.Slice(physical, func(i, j int) bool {
		if physical[i].metric != physical[j].metric {
			return physical[i].metric < physical[j].metric
		}
		return physical[i].interfaceIndex < physical[j].interfaceIndex
	})
	return physical[0], nil
}
