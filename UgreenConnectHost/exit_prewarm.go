package main

import (
	"context"
	"sort"
	"sync"
)

type accExitTargetResolver func(context.Context, string) (string, uint64, uint8, error)

func resolveACCExitTargetsConcurrently(ctx context.Context, snsByGroup map[string]string, resolve accExitTargetResolver) ([]edgeAccResolveItem, []edgeAccUnresolvedItem) {
	if resolve == nil || len(snsByGroup) == 0 {
		return nil, nil
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	resolved := make([]edgeAccResolveItem, 0, len(snsByGroup))
	unresolved := make([]edgeAccUnresolvedItem, 0)
	for sn, group := range snsByGroup {
		sn, group := sn, group
		wg.Add(1)
		go func() {
			defer wg.Done()
			nel, route40, _, err := resolve(ctx, sn)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				unresolved = append(unresolved, edgeAccUnresolvedItem{SN: sn, Group: group, Reason: err.Error()})
				return
			}
			resolved = append(resolved, edgeAccResolveItem{
				SN: sn, NEL: nel, Route40: route40, RouteLabel: uint32(route40 & 0xffffffff), Group: group,
			})
		}()
	}
	wg.Wait()
	sort.Slice(resolved, func(i, j int) bool {
		if resolved[i].Group != resolved[j].Group {
			return resolved[i].Group < resolved[j].Group
		}
		return resolved[i].SN < resolved[j].SN
	})
	sort.Slice(unresolved, func(i, j int) bool {
		if unresolved[i].Group != unresolved[j].Group {
			return unresolved[i].Group < unresolved[j].Group
		}
		return unresolved[i].SN < unresolved[j].SN
	})
	return resolved, unresolved
}
