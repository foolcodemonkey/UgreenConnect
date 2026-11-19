package main

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type renderedRoutePlanConfig struct {
	Tun struct {
		Plan renderedRoutePlan `yaml:"ugreenconnect-route-plan"`
	} `yaml:"tun"`
}

type renderedRoutePlan struct {
	Version            string                 `yaml:"version"`
	Mode               int                    `yaml:"mode"`
	Direction          int                    `yaml:"direction"`
	CaptureAll         bool                   `yaml:"capture-all"`
	StableGeoVersion   string                 `yaml:"stable-geo-version"`
	PolicyGroupVersion string                 `yaml:"policy-group-version"`
	DynamicPoolVersion string                 `yaml:"dynamic-pool-version"`
	IPGroups           []renderedRouteIPGroup `yaml:"ip-groups"`
}

type renderedRouteIPGroup struct {
	ID         string `yaml:"id"`
	Kind       string `yaml:"kind"`
	File       string `yaml:"file"`
	Generation string `yaml:"generation"`
}

type coreRoutePlanStatus struct {
	State            string `json:"state"`
	Version          string `json:"version"`
	StableInstallKey string `json:"stableInstallKey"`
	RouteCount       int    `json:"routeCount"`
	Error            string `json:"error"`
}

func (s *supervisor) verifyCoreRoutePlanReady(generated []byte) error {
	var config renderedRoutePlanConfig
	if err := yaml.Unmarshal(generated, &config); err != nil || strings.TrimSpace(config.Tun.Plan.Version) == "" {
		return nil
	}
	s.mu.Lock()
	kind, addr, secret := s.kind, s.addr, s.cfg.secret
	s.mu.Unlock()
	deadline := time.Now().Add(15 * time.Second)
	var lastErr error
	for {
		client, baseURL, err := controllerHTTPClient(kind, addr, 3*time.Second)
		if err == nil {
			body, requestErr := doControllerJSONRequest(client, "GET", baseURL+"/runtime/route-plan", secret, nil)
			if requestErr == nil {
				var status coreRoutePlanStatus
				if jsonErr := json.Unmarshal(body, &status); jsonErr == nil {
					if status.State == "READY" && status.Version == config.Tun.Plan.Version && status.StableInstallKey != "" {
						hostInfof("core route plan verified: version=%s stableInstallKey=%s routes=%d", status.Version, status.StableInstallKey, status.RouteCount)
						return nil
					}
					lastErr = fmt.Errorf("state=%s version=%s target=%s routes=%d error=%s", status.State, status.Version, config.Tun.Plan.Version, status.RouteCount, status.Error)
				} else {
					lastErr = jsonErr
				}
			} else {
				lastErr = requestErr
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("core route plan not ready: %w", lastErr)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (s *supervisor) tryPatchCoreDynamicWhiteRoutes(original, generated []byte) (bool, error) {
	var oldConfig, newConfig renderedRoutePlanConfig
	if yaml.Unmarshal(original, &oldConfig) != nil || yaml.Unmarshal(generated, &newConfig) != nil {
		return false, nil
	}
	oldPlan, newPlan := oldConfig.Tun.Plan, newConfig.Tun.Plan
	if oldPlan.Version == "" || newPlan.Version == "" ||
		oldPlan.Mode != newPlan.Mode || oldPlan.Direction != newPlan.Direction || oldPlan.CaptureAll != newPlan.CaptureAll ||
		oldPlan.StableGeoVersion != newPlan.StableGeoVersion || oldPlan.PolicyGroupVersion != newPlan.PolicyGroupVersion {
		return false, nil
	}
	oldGroup, oldOK := findRenderedRouteIPGroup(oldPlan.IPGroups, "white-dns-dynamic")
	newGroup, newOK := findRenderedRouteIPGroup(newPlan.IPGroups, "white-dns-dynamic")
	if !oldOK || !newOK || oldGroup.Generation == newGroup.Generation {
		return false, nil
	}
	oldPrefixes, err := readRenderedRouteIPGroup(oldGroup.File)
	if err != nil {
		return false, err
	}
	newPrefixes, err := readRenderedRouteIPGroup(newGroup.File)
	if err != nil {
		return false, err
	}
	add, remove := diffRoutePrefixStrings(oldPrefixes, newPrefixes)
	payload, err := json.Marshal(map[string]any{
		"baseGeneration":     oldGroup.Generation,
		"generation":         newGroup.Generation,
		"planVersion":        newPlan.Version,
		"dynamicPoolVersion": newPlan.DynamicPoolVersion,
		"add":                add,
		"remove":             remove,
	})
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	kind, addr, secret := s.kind, s.addr, s.cfg.secret
	s.mu.Unlock()
	client, baseURL, err := controllerHTTPClient(kind, addr, 30*time.Second)
	if err != nil {
		return false, err
	}
	if _, err := doControllerJSONRequest(client, "PATCH", baseURL+"/runtime/route-plan/groups/white-dns-dynamic", secret, payload); err != nil {
		return false, err
	}
	hostInfof("whiteDns dynamic route group patched: base=%s generation=%s add=%d remove=%d", oldGroup.Generation, newGroup.Generation, len(add), len(remove))
	return true, nil
}

func findRenderedRouteIPGroup(groups []renderedRouteIPGroup, id string) (renderedRouteIPGroup, bool) {
	for _, group := range groups {
		if strings.TrimSpace(group.ID) == id && strings.TrimSpace(group.Kind) == "dynamic" {
			return group, true
		}
	}
	return renderedRouteIPGroup{}, false
}

func readRenderedRouteIPGroup(path string) ([]string, error) {
	raw, err := os.ReadFile(strings.TrimSpace(path))
	if err != nil {
		return nil, err
	}
	var prefixes []string
	for lineNo, line := range strings.Split(string(raw), "\n") {
		value := strings.TrimSpace(line)
		if value == "" || strings.HasPrefix(value, "#") {
			continue
		}
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			return nil, fmt.Errorf("%s line %d: %w", path, lineNo+1, err)
		}
		prefixes = append(prefixes, prefix.Masked().String())
	}
	return canonicalRoutePrefixes(prefixes), nil
}

func diffRoutePrefixStrings(oldPrefixes, newPrefixes []string) (add, remove []string) {
	oldSet := make(map[string]struct{}, len(oldPrefixes))
	newSet := make(map[string]struct{}, len(newPrefixes))
	for _, prefix := range oldPrefixes {
		oldSet[prefix] = struct{}{}
	}
	for _, prefix := range newPrefixes {
		newSet[prefix] = struct{}{}
		if _, exists := oldSet[prefix]; !exists {
			add = append(add, prefix)
		}
	}
	for _, prefix := range oldPrefixes {
		if _, exists := newSet[prefix]; !exists {
			remove = append(remove, prefix)
		}
	}
	return add, remove
}
