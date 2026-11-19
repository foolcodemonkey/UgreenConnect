package main

import (
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"strconv"
	"strings"
)

var (
	errStaleExitGeneration  = errors.New("STALE_EXIT_GENERATION")
	errExitTargetMismatch   = errors.New("EXIT_TARGET_MISMATCH")
	errExitRouteUnavailable = errors.New("EXIT_ROUTE_UNAVAILABLE")
)

type accExitTarget struct {
	Code        string `json:"code"`
	ProxyName   string `json:"proxyName"`
	SN          string `json:"sn"`
	NEL         string `json:"nel,omitempty"`
	Route40     uint64 `json:"route40,omitempty"`
	RouteExt    uint8  `json:"routeExt,omitempty"`
	RouteLabel  uint32 `json:"routeLabel,omitempty"`
	RouteSource string `json:"routeSource,omitempty"`
	Generation  uint64 `json:"generation"`
	IsDefault   bool   `json:"isDefault"`
}

type routeResolveV2Request struct {
	DstIP      string `json:"dstIP"`
	ExitCode   string `json:"exitCode"`
	ExitSN     string `json:"exitSN"`
	Generation uint64 `json:"generation"`
	SessionKey string `json:"sessionKey,omitempty"`
}

func buildACCExitTargets(acc edgeAccConfigUpdate, vnet edgeVNetIPUpdate) ([]accExitTarget, uint64, error) {
	codeToSN := make(map[string]string, len(vnet.ExportEdge))
	knownSN := make(map[string]struct{}, len(vnet.ExportEdge))
	for _, edge := range vnet.ExportEdge {
		sn := strings.TrimSpace(edge.Serial)
		if sn == "" {
			continue
		}
		knownSN[sn] = struct{}{}
		code := normalizeExitCode(edge.Code)
		if code == "" {
			continue
		}
		if existing := codeToSN[code]; existing != "" && existing != sn {
			return nil, 0, fmt.Errorf("duplicate vnet exit code %s maps to %s and %s", code, existing, sn)
		}
		codeToSN[code] = sn
	}

	targets := make([]accExitTarget, 0, len(acc.Groups))
	seenCode := make(map[string]struct{}, len(acc.Groups))
	defaultIndex := -1
	for i, group := range acc.Groups {
		code := normalizeExitCode(group.Code)
		if code == "" {
			code = normalizeExitCode(groupNameOrCode(group))
		}
		if code == "" || code == "UNKNOWN" {
			return nil, 0, fmt.Errorf("acc group %d has no usable exit code", i)
		}
		if _, exists := seenCode[code]; exists {
			return nil, 0, fmt.Errorf("duplicate acc exit code %s", code)
		}
		seenCode[code] = struct{}{}

		codeSN := strings.TrimSpace(codeToSN[code])
		explicitSN := ""
		for _, candidate := range group.ExportList {
			candidate = strings.TrimSpace(candidate)
			if candidate == "" {
				continue
			}
			if _, ok := knownSN[candidate]; ok {
				explicitSN = candidate
				break
			}
		}
		if codeSN != "" && explicitSN != "" && codeSN != explicitSN {
			return nil, 0, fmt.Errorf("acc exit %s code maps to %s but exportList maps to %s", code, codeSN, explicitSN)
		}
		sn := codeSN
		if sn == "" {
			sn = explicitSN
		}
		if sn == "" {
			return nil, 0, fmt.Errorf("acc exit %s has no SN in vnet catalog", code)
		}

		isDefault := group.Default
		if isDefault {
			if defaultIndex >= 0 {
				return nil, 0, fmt.Errorf("multiple default acc exits: %s and %s", targets[defaultIndex].Code, code)
			}
			defaultIndex = len(targets)
		}
		targets = append(targets, accExitTarget{
			Code:      code,
			ProxyName: accProxyGroupName(group, i),
			SN:        sn,
			IsDefault: isDefault,
		})
	}
	if len(targets) == 0 {
		return nil, 0, errors.New("no acc exit targets")
	}
	if defaultIndex < 0 {
		targets[0].IsDefault = true
	}

	generation := hashACCExitTargets(acc.Mode, acc.Direction, targets)
	for i := range targets {
		targets[i].Generation = generation
	}
	return targets, generation, nil
}

func normalizeExitCode(value string) string {
	return sanitizeProxyGroupToken(strings.TrimSpace(value))
}

func hashACCExitTargets(mode, direction int, targets []accExitTarget) uint64 {
	canonical := make([]string, 0, len(targets))
	for _, target := range targets {
		canonical = append(canonical, strings.Join([]string{
			target.Code,
			target.ProxyName,
			target.SN,
			strconv.FormatBool(target.IsDefault),
		}, "|"))
	}
	sort.Strings(canonical)
	h := fnv.New64a()
	_, _ = h.Write([]byte(strconv.Itoa(mode)))
	_, _ = h.Write([]byte{'|'})
	_, _ = h.Write([]byte(strconv.Itoa(direction)))
	for _, item := range canonical {
		_, _ = h.Write([]byte{'|'})
		_, _ = h.Write([]byte(item))
	}
	generation := h.Sum64()
	if generation == 0 {
		return 1
	}
	return generation
}

func findACCExitTarget(targets []accExitTarget, code string) (accExitTarget, bool) {
	code = normalizeExitCode(code)
	for _, target := range targets {
		if target.Code == code {
			return target, true
		}
	}
	return accExitTarget{}, false
}

func (r *routeResolver) currentExitTargetsForACC(acc edgeAccConfigUpdate) ([]accExitTarget, uint64, error) {
	if r == nil {
		return nil, 0, errors.New("route resolver unavailable")
	}
	r.vnetMu.RLock()
	vnet := r.vnetConfig
	r.vnetMu.RUnlock()
	return buildACCExitTargets(acc, vnet)
}

func targetSNsByGroup(targets []accExitTarget) map[string]string {
	out := make(map[string]string, len(targets))
	for _, target := range targets {
		if target.SN != "" {
			out[target.SN] = target.Code
		}
	}
	return out
}
