package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mqttgateway "github.com/oceanbluecloud/UgreenConnect/mihomo-host/internal/mqttgateway"
)

type routeResolveResult struct {
	DstIP      string   `json:"dstIP"`
	DstSN      string   `json:"dstSN"`
	DstNEL     string   `json:"dstNEL"`
	DstNELs    []string `json:"dstNELs,omitempty"`
	Route40    uint64   `json:"route40"`
	RouteExt   uint8    `json:"routeExt"`
	RouteLabel uint32   `json:"routeLabel"`
	Source     string   `json:"routeLabelSource"`
	IPPrefix   string   `json:"ipPrefix,omitempty"`
	ExitCode   string   `json:"exitCode,omitempty"`
	Generation uint64   `json:"generation,omitempty"`
}

const routeResolverLogSampleN = uint64(10000)
const queryDevicesMinInterval = 400 * time.Millisecond
const accRouteCacheFreshWindow = 5 * time.Minute

var routeResolverLogCounter atomic.Uint64

type accTargetRoute struct {
	SN         string
	NEL        string
	Route40    uint64
	RouteExt   uint8
	RouteLabel uint32
	Source     string
	Group      string
	UpdatedAt  time.Time
}

type primaryRouteSnapshot struct {
	PrimarySN  string
	PrimaryNEL string
	Route40    uint64
	RouteExt   uint8
	RouteLabel uint32
	Source     string
	UpdatedAt  time.Time
}

type routeReadyState string

const (
	routeReadyOK      routeReadyState = "ok"
	routeReadyPending routeReadyState = "pending"
	routeReadyFailed  routeReadyState = "failed"
)

type routePendingError struct {
	Reason string
}

func (e *routePendingError) Error() string {
	if e == nil || strings.TrimSpace(e.Reason) == "" {
		return "route pending"
	}
	return "route pending: " + e.Reason
}

type ipSNCacheEntry struct {
	Prefix    netip.Prefix
	SN        string
	ExpiresAt time.Time
}

type snNELCacheEntry struct {
	NELs      []string
	ExpiresAt time.Time
	UpdatedAt time.Time
}

type persistedACCRouteState struct {
	RegisteredSerial string    `json:"registeredSerial"`
	SN               string    `json:"sn"`
	NEL              string    `json:"nel"`
	Route40          uint64    `json:"route40"`
	RouteExt         uint8     `json:"routeExt"`
	RouteLabel       uint32    `json:"routeLabel"`
	RouteSource      string    `json:"routeSource"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

type persistedACCRouteCacheFile struct {
	Routes map[string]persistedACCRouteState `json:"routes"`
}

type routeResolver struct {
	s       *supervisor
	gateway MqttGateway

	accUpdateMu     sync.Mutex
	accTransitionMu sync.RWMutex
	accTransition   *routeResolverACCTransition

	ipSNMu    sync.RWMutex
	ipSNCache []ipSNCacheEntry

	vnetMu     sync.RWMutex
	vnetConfig edgeVNetIPUpdate

	accMu     sync.RWMutex
	accConfig edgeAccConfigUpdate

	// exportMu guards exportSNList — a unified, deduplicated list of outbound
	// acceleration SN entries populated only from EDGE_VNET_IP.exportEdge.
	// Other control messages may carry similarly named fields, but they are not
	// selectable or routeable SN authority.
	exportMu     sync.RWMutex
	exportSNList []exportSNEntry

	snNELMu    sync.RWMutex
	snNELCache map[string]snNELCacheEntry

	lastGoodRouteMu sync.RWMutex
	lastGoodRoutes  map[string]persistedACCRouteState

	selectedAccMu sync.RWMutex
	selectedAccSN string
	selectedAccAt time.Time

	accRouteStateMu sync.RWMutex
	accRouteStates  map[string]accRouteState

	queryDevicesMu        sync.Mutex
	queryDevicesInFlight  bool
	lastQueryDevicesStart time.Time
}

type routeResolverReloadSnapshot struct {
	accConfig      edgeAccConfigUpdate
	vnetConfig     edgeVNetIPUpdate
	lastGoodRoutes map[string]persistedACCRouteState
	selectedAccSN  string
	selectedAccAt  time.Time
}

type accRouteState struct {
	Status      string
	NEL         string
	Route40     uint64
	RouteExt    uint8
	RouteLabel  uint32
	RouteSource string
	Error       string
	UpdatedAt   time.Time
}

// exportSNEntry is a single outbound acceleration device entry in the ACC
// export SN list. Entries are sourced from EDGE_VNET_IP.exportEdge and
// deduplicated by SN.
type exportSNEntry struct {
	SN        string // device serial number
	Code      string // group code, e.g. "US", "HK" — used for UI label
	Name      string // human-readable group name from ACC payload
	IsDefault bool   // true for the default ACC group
	Source    string // "acc"
}

type accDeviceItem struct {
	SN          string    `json:"sn"`
	Code        string    `json:"code"`
	IsDefault   bool      `json:"isDefault"`
	IsSelected  bool      `json:"isSelected"`
	Source      string    `json:"source,omitempty"`
	RouteStatus string    `json:"routeStatus,omitempty"`
	Route40     uint64    `json:"route40,omitempty"`
	RouteExt    uint8     `json:"routeExt,omitempty"`
	RouteLabel  uint32    `json:"routeLabel,omitempty"`
	RouteSource string    `json:"routeSource,omitempty"`
	Error       string    `json:"error,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt,omitempty"`
}

type accDeviceListData struct {
	SelectedSN string          `json:"selectedSN,omitempty"`
	DefaultSN  string          `json:"defaultSN,omitempty"`
	UpdatedAt  time.Time       `json:"updatedAt"`
	Devices    []accDeviceItem `json:"devices"`
}

type selectedACCDeviceState struct {
	SelectedSN string    `json:"selectedSN"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

type accDeviceDescriptor struct {
	SN         string
	Code       string
	Source     string
	IsDefault  bool
	GroupLabel string
}

type edgeVNetIPExport struct {
	Serial   string   `json:"serial"`
	Code     string   `json:"code,omitempty"`
	Index    int      `json:"index,omitempty"`
	VNetIP   string   `json:"vnetIp"`
	ExportIP []string `json:"exportIp"`
}

type edgeVNetIPUpdate struct {
	VNetIP     string             `json:"vnetip"`
	ExportEdge []edgeVNetIPExport `json:"exportEdge"`
	UpdatedAt  string             `json:"updatedAt,omitempty"`
}

type edgePolicyCatalog struct {
	Version     string `json:"version,omitempty"`
	Digest      string `json:"digest,omitempty"`
	DomainCount int    `json:"domainCount,omitempty"`
	IPCount     int    `json:"ipCount,omitempty"`
}

type edgePolicySelection struct {
	WhiteDomainTags   []string `json:"whiteDomainTags,omitempty"`
	BlackDomainTags   []string `json:"blackDomainTags,omitempty"`
	WhiteIPTags       []string `json:"whiteIpTags,omitempty"`
	BlackIPTags       []string `json:"blackIpTags,omitempty"`
	WhitePortTags     []string `json:"whitePortTags,omitempty"`
	BlackPortTags     []string `json:"blackPortTags,omitempty"`
	ManualWhiteDomain []string `json:"manualWhiteDomains,omitempty"`
	ManualBlackDomain []string `json:"manualBlackDomains,omitempty"`
	ManualWhiteIP     []string `json:"manualWhiteIPs,omitempty"`
	ManualBlackIP     []string `json:"manualBlackIPs,omitempty"`
	ManualWhitePort   []string `json:"manualWhitePorts,omitempty"`
	ManualBlackPort   []string `json:"manualBlackPorts,omitempty"`
}

type edgePolicySelectionNormalization struct {
	Source                  string `json:"source,omitempty"`
	CatalogExcluded         int    `json:"catalogExcluded,omitempty"`
	SuppressedLegacyIPRules int    `json:"suppressedLegacyIpRules,omitempty"`
}

type edgeAccGroup struct {
	Name             string               `json:"name"`
	Code             string               `json:"code"`
	ExportList       []string             `json:"exportList"`
	Default          bool                 `json:"default"`
	WhiteIP          string               `json:"whiteIp,omitempty"`
	WhiteDNS         string               `json:"whiteDns,omitempty"`
	WhiteDomain      string               `json:"whiteDomain,omitempty"`
	WhitePort        string               `json:"whitePort,omitempty"`
	BlackIP          string               `json:"blackIp,omitempty"`
	BlackDomain      string               `json:"blackDomain,omitempty"`
	BlackPort        string               `json:"blackPort,omitempty"`
	Scope            string               `json:"scope,omitempty"`
	BlackIPScope     string               `json:"blackIpScope,omitempty"`
	BlackDomainScope string               `json:"blackDomainScope,omitempty"`
	BlackPortScope   string               `json:"blackPortScope,omitempty"`
	Selection        *edgePolicySelection `json:"selection,omitempty"`
}

type edgeAccConfigUpdate struct {
	SchemaVersion          int                               `json:"schemaVersion,omitempty"`
	Catalog                *edgePolicyCatalog                `json:"catalog,omitempty"`
	Mode                   int                               `json:"mode"`
	Direction              int                               `json:"direction"`
	Groups                 []edgeAccGroup                    `json:"groups"`
	VnetIP                 *edgeVNetIPUpdate                 `json:"vnetIp,omitempty"`
	SelectionNormalization *edgePolicySelectionNormalization `json:"selectionNormalization,omitempty"`
	UpdatedAt              string                            `json:"updatedAt,omitempty"`
}

func newRouteResolver(s *supervisor, gw MqttGateway) *routeResolver {
	timeout := s.cfg.routeResolverTimeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	r := &routeResolver{
		s:              s,
		gateway:        gw,
		snNELCache:     make(map[string]snNELCacheEntry),
		lastGoodRoutes: make(map[string]persistedACCRouteState),
		accRouteStates: make(map[string]accRouteState),
	}
	if store := s.ensureRuntimeCacheStore(); store != nil {
		if err := store.Load(); err != nil {
			hostWarnf("runtime cache load before route resolver init failed: path=%s err=%v", store.Path(), err)
		}
		if snapshot := store.Snapshot(); snapshot.PendingAccConfig != nil || snapshot.PendingAccGeneration != 0 {
			hostWarnf("discarding uncommitted ACC transaction from runtime cache: pendingGeneration=%d path=%s", snapshot.PendingAccGeneration, store.Path())
			if err := store.Update(func(data *runtimeCacheFile) {
				data.PendingAccConfig = nil
				data.PendingAccGeneration = 0
			}); err != nil {
				hostWarnf("discard uncommitted ACC transaction failed: path=%s err=%v", store.Path(), err)
			}
		}
	}
	edgeAccErr := r.loadEdgeAccConfigFromDisk()
	vnetErr := r.loadVNetIPMappingsFromDisk()
	routeCacheErr := r.loadPersistedACCRoutesFromDisk()
	selectedErr := r.loadSelectedACCDeviceFromDisk()
	//#region debug-point acc-device-ui-empty-startup
	hostInfof(
		"ACC debug routeResolver init runtimeDir=%s edgeAccFile=%s edgeAccErr=%v vnetFile=%s vnetErr=%v routeCacheFile=%s routeCacheErr=%v selectedFile=%s selectedErr=%v",
		r.s.cfg.runtimeDir,
		debugDescribeFile(r.accConfigFilePath()),
		edgeAccErr,
		debugDescribeFile(r.mappingFilePath()),
		vnetErr,
		debugDescribeFile(r.accRouteCacheFilePath()),
		routeCacheErr,
		debugDescribeFile(r.selectedACCDeviceFilePath()),
		selectedErr,
	)
	//#endregion
	s.refreshConnectionSnapshot()
	return r
}

func (r *routeResolver) runtimeCacheStore() *runtimeCacheStore {
	if r == nil || r.s == nil {
		return nil
	}
	return r.s.ensureRuntimeCacheStore()
}

func (r *routeResolver) clearRuntimeState() {
	r.ipSNMu.Lock()
	r.ipSNCache = nil
	r.ipSNMu.Unlock()

	r.vnetMu.Lock()
	r.vnetConfig = edgeVNetIPUpdate{}
	r.vnetMu.Unlock()
	r.clearExportSNList()

	r.accMu.Lock()
	r.accConfig = edgeAccConfigUpdate{}
	r.accMu.Unlock()

	r.snNELMu.Lock()
	r.snNELCache = make(map[string]snNELCacheEntry)
	r.snNELMu.Unlock()

	r.lastGoodRouteMu.Lock()
	r.lastGoodRoutes = make(map[string]persistedACCRouteState)
	r.lastGoodRouteMu.Unlock()

	r.selectedAccMu.Lock()
	r.selectedAccSN = ""
	r.selectedAccAt = time.Time{}
	r.selectedAccMu.Unlock()

	r.accRouteStateMu.Lock()
	r.accRouteStates = make(map[string]accRouteState)
	r.accRouteStateMu.Unlock()
}

func (r *routeResolver) reloadRuntimeStateFromDisk() {
	snapshot := r.snapshotRuntimeStateForReload()
	r.clearRuntimeState()
	accErr := r.loadEdgeAccConfigFromDisk()
	if os.IsNotExist(accErr) {
		r.restoreACCConfigForReload(snapshot.accConfig)
	} else if accErr != nil {
		hostWarnf("runtime cache reload acc failed: err=%v", accErr)
	}
	vnetErr := r.loadVNetIPMappingsFromDisk()
	if os.IsNotExist(vnetErr) {
		r.restoreVNetConfigForReload(snapshot.vnetConfig)
	} else if vnetErr != nil {
		hostWarnf("runtime cache reload vnetip failed: err=%v", vnetErr)
	} else if len(snapshot.vnetConfig.ExportEdge) > 0 && !r.hasVNetConfigForReload() {
		r.restoreVNetConfigForReload(snapshot.vnetConfig)
	}
	routesErr := r.loadPersistedACCRoutesFromDisk()
	if os.IsNotExist(routesErr) {
		r.restoreLastGoodRoutesForReload(snapshot.lastGoodRoutes)
	} else if routesErr != nil {
		hostWarnf("runtime cache reload routes failed: err=%v", routesErr)
	} else if len(snapshot.lastGoodRoutes) > 0 && !r.hasLastGoodRoutesForReload() {
		r.restoreLastGoodRoutesForReload(snapshot.lastGoodRoutes)
	}
	selectedErr := r.loadSelectedACCDeviceFromDisk()
	if os.IsNotExist(selectedErr) {
		r.restoreSelectedACCForReload(snapshot.selectedAccSN, snapshot.selectedAccAt)
	} else if selectedErr != nil {
		hostWarnf("runtime cache reload selected acc failed: err=%v", selectedErr)
	} else if strings.TrimSpace(snapshot.selectedAccSN) != "" && !r.hasSelectedACCForReload() {
		r.restoreSelectedACCForReload(snapshot.selectedAccSN, snapshot.selectedAccAt)
	}
	hostInfof("runtime cache reloaded into route resolver: path=%s", r.s.runtimeCacheFilePath())
	if r.s != nil {
		r.s.refreshConnectionSnapshot()
	}
}

func (r *routeResolver) snapshotRuntimeStateForReload() routeResolverReloadSnapshot {
	r.accMu.RLock()
	accConfig := r.accConfig
	r.accMu.RUnlock()

	r.vnetMu.RLock()
	vnetConfig := r.vnetConfig
	r.vnetMu.RUnlock()

	r.lastGoodRouteMu.RLock()
	lastGoodRoutes := make(map[string]persistedACCRouteState, len(r.lastGoodRoutes))
	for sn, state := range r.lastGoodRoutes {
		lastGoodRoutes[sn] = state
	}
	r.lastGoodRouteMu.RUnlock()

	r.selectedAccMu.RLock()
	selectedAccSN := r.selectedAccSN
	selectedAccAt := r.selectedAccAt
	r.selectedAccMu.RUnlock()

	return routeResolverReloadSnapshot{
		accConfig:      accConfig,
		vnetConfig:     vnetConfig,
		lastGoodRoutes: lastGoodRoutes,
		selectedAccSN:  selectedAccSN,
		selectedAccAt:  selectedAccAt,
	}
}

func (r *routeResolver) restoreACCConfigForReload(acc edgeAccConfigUpdate) {
	if len(acc.Groups) == 0 && acc.Mode == 0 && acc.Direction == 0 && acc.VnetIP == nil {
		return
	}
	r.accMu.Lock()
	r.accConfig = acc
	r.accMu.Unlock()
	hostInfof("runtime cache reload acc preserved in-memory state: groups=%d", len(acc.Groups))
}

func (r *routeResolver) restoreVNetConfigForReload(vnet edgeVNetIPUpdate) {
	if len(vnet.ExportEdge) == 0 && strings.TrimSpace(vnet.VNetIP) == "" {
		return
	}
	r.vnetMu.Lock()
	r.vnetConfig = vnet
	r.vnetMu.Unlock()
	items := r.rebuildIPSNCache(vnet, edgeAccConfigUpdate{})
	r.mergeExportSNsFromVNetIP(vnet)
	r.reconcileSelectedACCDevice()
	hostInfof("runtime cache reload vnetip preserved in-memory state: exports=%d ipMappings=%d", len(vnet.ExportEdge), len(items))
}

func (r *routeResolver) hasVNetConfigForReload() bool {
	r.vnetMu.RLock()
	defer r.vnetMu.RUnlock()
	return len(r.vnetConfig.ExportEdge) > 0 || strings.TrimSpace(r.vnetConfig.VNetIP) != ""
}

func (r *routeResolver) restoreLastGoodRoutesForReload(routes map[string]persistedACCRouteState) {
	if len(routes) == 0 {
		return
	}
	r.lastGoodRouteMu.Lock()
	r.lastGoodRoutes = make(map[string]persistedACCRouteState, len(routes))
	for sn, state := range routes {
		r.lastGoodRoutes[sn] = state
	}
	r.lastGoodRouteMu.Unlock()
	hostInfof("runtime cache reload routes preserved in-memory state: count=%d", len(routes))
}

func (r *routeResolver) hasLastGoodRoutesForReload() bool {
	r.lastGoodRouteMu.RLock()
	defer r.lastGoodRouteMu.RUnlock()
	return len(r.lastGoodRoutes) > 0
}

func (r *routeResolver) restoreSelectedACCForReload(sn string, at time.Time) {
	sn = strings.TrimSpace(sn)
	if sn == "" {
		return
	}
	r.selectedAccMu.Lock()
	r.selectedAccSN = sn
	r.selectedAccAt = at
	r.selectedAccMu.Unlock()
	hostInfof("runtime cache reload selected acc preserved in-memory state: sn=%s", sn)
}

func (r *routeResolver) hasSelectedACCForReload() bool {
	r.selectedAccMu.RLock()
	defer r.selectedAccMu.RUnlock()
	return strings.TrimSpace(r.selectedAccSN) != ""
}

func (r *routeResolver) ResolveRouteLabelByDstIP(ctx context.Context, dstIP string) (*routeResolveResult, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(dstIP))
	if err != nil {
		return nil, fmt.Errorf("invalid dstIP: %w", err)
	}
	sn, prefix, _, err := r.resolveSNByDstIP(ctx, addr)
	if err != nil {
		r.writeACCSNSnapshot(addr.String(), "", "", err)
		return nil, err
	}
	nels, _, err := r.resolveNELBySN(ctx, sn)
	if err != nil {
		r.writeMQTTSnapshot(sn, nil, err)
		return nil, err
	}
	if len(nels) == 0 {
		err = errors.New("empty nels for sn")
		r.writeMQTTSnapshot(sn, nil, err)
		return nil, err
	}
	dstNEL := strings.TrimSpace(nels[0])
	route40, ok := nelAddrToRouteLabel(dstNEL)
	if !ok || route40 == 0 {
		err = fmt.Errorf("invalid nel for route label: %q", dstNEL)
		r.writeRouteLabelSnapshot(addr.String(), sn, dstNEL, 0, "mqtt-target-nel", err)
		return nil, err
	}
	res := &routeResolveResult{
		DstIP:      addr.String(),
		DstSN:      sn,
		DstNEL:     dstNEL,
		DstNELs:    nels,
		Route40:    route40,
		RouteExt:   uint8((route40 >> 32) & 0xff),
		RouteLabel: uint32(route40 & 0xffffffff),
		Source:     "mqtt-target-nel",
		IPPrefix:   prefix,
	}
	r.writeRouteLabelSnapshot(addr.String(), sn, dstNEL, route40, res.Source, nil)
	if sample := routeResolverLogCounter.Add(1); sample == 1 || sample%routeResolverLogSampleN == 0 {
		hostDebugf("[ROUTE_RESOLVER] sample=%d dst=%s sn=%s nel=%s route=%d source=%s",
			sample, res.DstIP, res.DstSN, res.DstNEL, res.Route40, res.Source)
	}
	return res, nil
}

func (r *routeResolver) ResolveRouteLabelForExit(ctx context.Context, req routeResolveV2Request) (*routeResolveResult, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(req.DstIP))
	if err != nil {
		return nil, fmt.Errorf("invalid dstIP: %w", err)
	}

	targets, generation, err := r.exitTargetsForGeneration(req.Generation)
	if err != nil {
		return nil, err
	}
	target, ok := findACCExitTarget(targets, req.ExitCode)
	if !ok {
		return nil, fmt.Errorf("%w: unknown exit code %q", errExitTargetMismatch, req.ExitCode)
	}
	if strings.TrimSpace(req.ExitSN) == "" || strings.TrimSpace(req.ExitSN) != target.SN {
		return nil, fmt.Errorf("%w: exit=%s requestedSN=%q currentSN=%q", errExitTargetMismatch, target.Code, req.ExitSN, target.SN)
	}

	nels, source, err := r.resolveNELBySN(ctx, target.SN)
	if err != nil {
		return nil, fmt.Errorf("%w: exit=%s sn=%s: %v", errExitRouteUnavailable, target.Code, target.SN, err)
	}
	if len(nels) == 0 {
		return nil, fmt.Errorf("%w: exit=%s sn=%s has no NEL", errExitRouteUnavailable, target.Code, target.SN)
	}
	dstNEL := strings.TrimSpace(nels[0])
	route40, ok := nelAddrToRouteLabel(dstNEL)
	if !ok || route40 == 0 {
		return nil, fmt.Errorf("%w: exit=%s sn=%s invalid NEL %q", errExitRouteUnavailable, target.Code, target.SN, dstNEL)
	}
	res := &routeResolveResult{
		DstIP:      addr.String(),
		DstSN:      target.SN,
		DstNEL:     dstNEL,
		DstNELs:    append([]string(nil), nels...),
		Route40:    route40,
		RouteExt:   uint8((route40 >> 32) & 0xff),
		RouteLabel: uint32(route40 & 0xffffffff),
		Source:     "explicit-exit/" + source,
		IPPrefix:   "exit:" + target.Code,
		ExitCode:   target.Code,
		Generation: generation,
	}
	r.writeRouteLabelSnapshot(addr.String(), target.SN, dstNEL, route40, res.Source, nil)
	return res, nil
}

func (r *routeResolver) ResolvePrimaryACCRemoteRoute(ctx context.Context) (*accTargetRoute, error) {
	target, state, err := r.TryResolvePrimaryACCRemoteRoute(ctx)
	if state == routeReadyPending && err != nil {
		return nil, err
	}
	return target, err
}

func (r *routeResolver) TryResolvePrimaryACCRemoteRoute(ctx context.Context) (*accTargetRoute, routeReadyState, error) {
	sn, group, _, ok := r.preferredACCExit()
	if !ok {
		return nil, routeReadyPending, &routePendingError{Reason: "no_export_sn_from_vnet"}
	}
	if cached, ok := r.lookupLastGoodRouteForSN(sn, group); ok {
		return cached, routeReadyOK, nil
	}
	nels, source, err := r.resolveNELBySN(ctx, sn)
	if err != nil {
		return classifyPrimaryACCRemoteRouteError(err)
	}
	if len(nels) == 0 {
		return nil, routeReadyPending, &routePendingError{Reason: "empty_nels_for_primary_acc_sn"}
	}
	dstNEL := strings.TrimSpace(nels[0])
	route40, ok := nelAddrToRouteLabel(dstNEL)
	if !ok || route40 == 0 {
		return nil, routeReadyFailed, fmt.Errorf("invalid nel for route label: %q", dstNEL)
	}
	target := &accTargetRoute{
		SN:         sn,
		NEL:        dstNEL,
		Route40:    route40,
		RouteExt:   uint8((route40 >> 32) & 0xff),
		RouteLabel: uint32(route40 & 0xffffffff),
		Source:     source,
		Group:      group,
		UpdatedAt:  time.Now(),
	}
	r.rememberLastGoodRoute(target)
	return target, routeReadyOK, nil
}

func (r *routeResolver) ExportPrimaryRouteSnapshot() (*accTargetRoute, bool) {
	if r == nil {
		return nil, false
	}
	sn, group, _, ok := r.preferredACCExit()
	if !ok {
		return nil, false
	}
	if cached, ok := r.lookupLastGoodRouteForSN(sn, group); ok {
		return cached, true
	}
	entry, ok := r.lookupNELCacheEntryBySN(sn)
	if !ok || len(entry.NELs) == 0 {
		return nil, false
	}
	dstNEL := strings.TrimSpace(entry.NELs[0])
	route40, ok := nelAddrToRouteLabel(dstNEL)
	if !ok || route40 == 0 {
		return nil, false
	}
	return &accTargetRoute{
		SN:         sn,
		NEL:        dstNEL,
		Route40:    route40,
		RouteExt:   uint8((route40 >> 32) & 0xff),
		RouteLabel: uint32(route40 & 0xffffffff),
		Source:     "sn-nel-cache",
		Group:      group,
		UpdatedAt:  entry.UpdatedAt,
	}, true
}

// ExportSNGroupLabel returns the human-readable group label (Name if set,
// Code otherwise) for the given SN from the unified exportSNList.
// Returns an empty string when the SN is not found.
func (r *routeResolver) ExportSNGroupLabel(sn string) string {
	if r == nil || strings.TrimSpace(sn) == "" {
		return ""
	}
	r.exportMu.RLock()
	defer r.exportMu.RUnlock()
	for _, e := range r.exportSNList {
		if e.SN == sn {
			if n := strings.TrimSpace(e.Name); n != "" {
				return n
			}
			return strings.TrimSpace(e.Code)
		}
	}
	return ""
}

// ExportSNDisplayLabel returns the label users expect to see in the UI.
// ACC group Name may be an internal encoded identifier, while Code carries
// the short region label such as HK/US.
func (r *routeResolver) ExportSNDisplayLabel(sn string) string {
	sn = strings.TrimSpace(sn)
	if r == nil || sn == "" {
		return ""
	}
	catalog, _ := r.buildACCDeviceCatalog()
	if desc, ok := catalog[sn]; ok {
		if code := strings.TrimSpace(desc.Code); code != "" {
			return code
		}
		if label := strings.TrimSpace(desc.GroupLabel); label != "" {
			return label
		}
	}
	r.exportMu.RLock()
	defer r.exportMu.RUnlock()
	for _, e := range r.exportSNList {
		if e.SN == sn {
			if code := strings.TrimSpace(e.Code); code != "" {
				return code
			}
			return strings.TrimSpace(e.Name)
		}
	}
	return ""
}

func (r *routeResolver) HasACCExportSN() bool {
	_, _, _, ok := r.preferredACCExit()
	return ok
}

func classifyPrimaryACCRemoteRouteError(err error) (*accTargetRoute, routeReadyState, error) {
	if err == nil {
		return nil, routeReadyOK, nil
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	switch {
	case errors.Is(err, context.DeadlineExceeded),
		strings.Contains(msg, "device not found"),
		strings.Contains(msg, "empty nels"),
		strings.Contains(msg, "mqtt sn->nel empty"),
		strings.Contains(msg, "no_export_sn_from_acc"),
		strings.Contains(msg, "no_export_sn_from_vnet"),
		strings.Contains(msg, "timeout"),
		strings.Contains(msg, "deadline"):
		return nil, routeReadyPending, &routePendingError{Reason: strings.TrimSpace(err.Error())}
	default:
		return nil, routeReadyFailed, err
	}
}

func (r *routeResolver) resolveSNByDstIP(ctx context.Context, dst netip.Addr) (sn string, prefix string, source string, err error) {
	_ = ctx
	if hitSN, hitPrefix, ok := r.lookupSNSafely(dst); ok {
		r.writeACCSNSnapshot(dst.String(), hitSN, hitPrefix, nil)
		return hitSN, hitPrefix, "ip-prefix-map", nil
	}
	sn, group, err := r.lookupSNByACC()
	if err != nil {
		r.writeACCSNSnapshot(dst.String(), "", "", err)
		return "", "", "", err
	}
	prefix = "acc-group:" + group
	r.writeACCSNSnapshot(dst.String(), sn, group, nil)
	return sn, prefix, "acc-exportList-only", nil
}

func (r *routeResolver) lookupSNByACC() (string, string, error) {
	if sn, group, _, ok := r.preferredACCExit(); ok {
		return sn, group, nil
	}
	return "", "", errors.New("NO_EXPORT_SN_FROM_VNET: vnet exportEdge has no valid serial")
}

func firstExportSN(exportList []string) (string, bool) {
	for _, one := range exportList {
		v := strings.TrimSpace(one)
		if v != "" {
			return v, true
		}
	}
	return "", false
}

func groupNameOrCode(g edgeAccGroup) string {
	if v := strings.TrimSpace(g.Name); v != "" {
		return v
	}
	if v := strings.TrimSpace(g.Code); v != "" {
		return v
	}
	return "unknown"
}

func (r *routeResolver) resolveNELBySN(ctx context.Context, sn string) (nels []string, source string, err error) {
	sn = strings.TrimSpace(sn)
	if sn == "" {
		return nil, "", errors.New("empty sn")
	}
	if nels, ok := r.lookupNELBySN(sn); ok {
		r.writeMQTTSnapshot(sn, nels, nil)
		return nels, "mqtt-cache", nil
	}
	nels, err = r.fetchNELBySN(ctx, sn)
	if err != nil {
		return nil, "", err
	}
	r.snNELMu.Lock()
	r.snNELCache[sn] = snNELCacheEntry{
		NELs:      append([]string(nil), nels...),
		ExpiresAt: time.Now().Add(r.s.cfg.snNELCacheTTL),
		UpdatedAt: time.Now(),
	}
	r.snNELMu.Unlock()
	r.writeMQTTSnapshot(sn, nels, nil)
	return nels, "mqtt-api", nil
}

func (r *routeResolver) lookupSNSafely(dst netip.Addr) (string, string, bool) {
	now := time.Now()
	bestBits := -1
	bestSN := ""
	bestPrefix := ""

	r.ipSNMu.RLock()
	entries := r.ipSNCache
	for _, item := range entries {
		if !item.ExpiresAt.IsZero() && now.After(item.ExpiresAt) {
			continue
		}
		if !item.Prefix.Contains(dst) {
			continue
		}
		if item.Prefix.Bits() > bestBits {
			bestBits = item.Prefix.Bits()
			bestSN = item.SN
			bestPrefix = item.Prefix.String()
		}
	}
	r.ipSNMu.RUnlock()
	return bestSN, bestPrefix, bestBits >= 0
}

func (r *routeResolver) lookupNELBySN(sn string) ([]string, bool) {
	now := time.Now()
	r.snNELMu.RLock()
	item, ok := r.snNELCache[sn]
	r.snNELMu.RUnlock()
	if !ok || now.After(item.ExpiresAt) || len(item.NELs) == 0 {
		return nil, false
	}
	return append([]string(nil), item.NELs...), true
}

func (r *routeResolver) lookupNELCacheEntryBySN(sn string) (snNELCacheEntry, bool) {
	now := time.Now()
	r.snNELMu.RLock()
	item, ok := r.snNELCache[sn]
	r.snNELMu.RUnlock()
	if !ok || now.After(item.ExpiresAt) || len(item.NELs) == 0 {
		return snNELCacheEntry{}, false
	}
	return item, true
}

func (r *routeResolver) refreshIPSNCache(ctx context.Context) error {
	mappings, err := r.fetchVNetIPMappings(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	items := make([]ipSNCacheEntry, 0, len(mappings))
	for _, m := range mappings {
		for _, pfx := range m.Prefixes {
			items = append(items, ipSNCacheEntry{
				Prefix:    pfx,
				SN:        m.SN,
				ExpiresAt: now.Add(r.s.cfg.ipSNCacheTTL),
			})
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].Prefix.Bits() > items[j].Prefix.Bits()
	})
	r.ipSNMu.Lock()
	r.ipSNCache = items
	r.ipSNMu.Unlock()
	return nil
}

type vnetIPMapping struct {
	SN       string
	Prefixes []netip.Prefix
}

func (r *routeResolver) fetchVNetIPMappings(ctx context.Context) ([]vnetIPMapping, error) {
	_ = ctx
	r.vnetMu.RLock()
	vnet := r.vnetConfig
	r.vnetMu.RUnlock()
	return buildVNetMappings(vnet.ExportEdge)
}

func (r *routeResolver) fetchNELBySN(ctx context.Context, sn string) ([]string, error) {
	if r.gateway == nil {
		return nil, errors.New("mqtt gateway not initialized")
	}
	_ = r.subscribeMQTTDeviceTopicBySN(ctx, sn)
	nels, err := r.gateway.QueryNEL(ctx, sn)
	if err == nil && len(nels) > 0 {
		return nels, nil
	}

	_ = r.triggerMQTTQueryDevices(ctx)
	time.Sleep(350 * time.Millisecond)
	nels, retryErr := r.gateway.QueryNEL(ctx, sn)
	if retryErr == nil && len(nels) > 0 {
		return nels, nil
	}
	if retryErr != nil {
		return nil, retryErr
	}

	fallbackURL := strings.TrimSpace(r.s.cfg.snNELCtrlFallbackURL)
	if fallbackURL == "" {
		return nil, errors.New("mqtt sn->nel empty nels after retry")
	}

	targetURL := fallbackURL
	if strings.Contains(targetURL, "{sn}") {
		targetURL = strings.ReplaceAll(targetURL, "{sn}", sn)
	} else {
		targetURL = strings.TrimRight(targetURL, "/") + "/" + sn
	}

	fallbackReq, fallbackErr := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if fallbackErr != nil {
		return nil, fmt.Errorf("mqtt sn->nel retry failed, ctrl fallback url error: %w", fallbackErr)
	}
	if tok := strings.TrimSpace(r.s.cfg.snNELCtrlFallbackToken); tok != "" {
		fallbackReq.Header.Set("Authorization", "Bearer "+tok)
	}
	fallbackResp, fallbackDoErr := r.s.outboundHTTPClient().Do(fallbackReq)
	if fallbackDoErr != nil {
		return nil, fmt.Errorf("mqtt sn->nel retry failed, ctrl fallback do error: %w", fallbackDoErr)
	}
	defer fallbackResp.Body.Close()
	fallbackBody, _ := io.ReadAll(fallbackResp.Body)
	if fallbackResp.StatusCode >= 300 {
		return nil, fmt.Errorf("mqtt sn->nel retry failed, ctrl fallback status=%d body=%s", fallbackResp.StatusCode, strings.TrimSpace(string(fallbackBody)))
	}
	fallbackNELs, fallbackParseErr := parseMQTTSNToNELBody(fallbackBody)
	if fallbackParseErr != nil {
		return nil, fmt.Errorf("mqtt sn->nel retry failed, ctrl fallback parse error: %w", fallbackParseErr)
	}
	if len(fallbackNELs) == 0 {
		return nil, fmt.Errorf("mqtt sn->nel retry failed, ctrl fallback empty nels")
	}

	r.writeMQTTSnapshot(sn, fallbackNELs, nil)
	return fallbackNELs, nil
}

func (r *routeResolver) subscribeMQTTDeviceTopicBySN(ctx context.Context, sn string) error {
	if r.gateway == nil {
		return errors.New("mqtt gateway not initialized")
	}
	return r.gateway.SubscribeDevice(ctx, mqttgateway.SubscribeDeviceRequest{
		SN:       strings.TrimSpace(sn),
		DeviceID: strings.TrimSpace(sn),
	})
}

func (r *routeResolver) triggerMQTTQueryDevices(ctx context.Context) error {
	if r.gateway == nil {
		return errors.New("mqtt gateway not initialized")
	}
	now := time.Now()
	r.queryDevicesMu.Lock()
	if r.queryDevicesInFlight {
		r.queryDevicesMu.Unlock()
		hostDebugf("routeResolver: QueryDevices skipped (already running)")
		return nil
	}
	if !r.lastQueryDevicesStart.IsZero() && now.Sub(r.lastQueryDevicesStart) < queryDevicesMinInterval {
		wait := queryDevicesMinInterval - now.Sub(r.lastQueryDevicesStart)
		r.queryDevicesMu.Unlock()
		hostDebugf("routeResolver: QueryDevices skipped (throttled, waitRemaining=%s)", wait)
		return nil
	}
	r.queryDevicesInFlight = true
	r.lastQueryDevicesStart = now
	r.queryDevicesMu.Unlock()
	defer func() {
		r.queryDevicesMu.Lock()
		r.queryDevicesInFlight = false
		r.queryDevicesMu.Unlock()
	}()
	_, err := r.gateway.QueryDevices(ctx, true)
	return err
}

func parseMQTTSNToNELBody(body []byte) ([]string, error) {
	type payload struct {
		SN   string   `json:"sn"`
		NELs []string `json:"nels"`
	}
	parse := func(raw json.RawMessage) ([]string, error) {
		var p payload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return normalizeNELs(p.NELs), nil
	}
	var direct payload
	if err := json.Unmarshal(body, &direct); err == nil && len(direct.NELs) > 0 {
		return normalizeNELs(direct.NELs), nil
	}
	var env struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err == nil && len(env.Data) > 0 && string(env.Data) != "null" {
		nels, perr := parse(env.Data)
		if perr == nil && len(nels) > 0 {
			return nels, nil
		}
	}
	return nil, fmt.Errorf("decode mqtt sn->nel failed: %s", strings.TrimSpace(string(body)))
}

func normalizeNELs(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, one := range in {
		v := strings.TrimSpace(one)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func (r *routeResolver) writeVNetIPSnapshot(dstIP, sn, prefix string, err error) {
}

func (r *routeResolver) writeACCSNSnapshot(dstIP, sn, group string, err error) {
}

func (r *routeResolver) writeMQTTSnapshot(sn string, nels []string, err error) {
}

func (r *routeResolver) writeRouteLabelSnapshot(dstIP, sn, nel string, route40 uint64, source string, err error) {
}

func (r *routeResolver) applyEdgeVNetIPUpdate(req edgeVNetIPUpdate) (int, error) {
	req.UpdatedAt = time.Now().Format(time.RFC3339Nano)
	if err := r.writeVNetIPUpdateToDisk(req); err != nil {
		return 0, err
	}
	r.vnetMu.Lock()
	r.vnetConfig = req
	r.vnetMu.Unlock()
	items := r.rebuildIPSNCache(req, edgeAccConfigUpdate{})
	r.mergeExportSNsFromVNetIP(req)
	r.reconcileSelectedACCDevice()
	if r.s != nil {
		r.s.wakeRouteFinalize("vnetip-ready")
		r.s.notifyACCDeviceListChanged()
	}
	hostInfof("EDGE_VNET_IP applied as SN authority: exports=%d ipMappings=%d", len(req.ExportEdge), len(items))
	return len(items), nil
}

func (r *routeResolver) mergeExportSNsFromVNetIP(req edgeVNetIPUpdate) {
	r.exportMu.Lock()
	defer r.exportMu.Unlock()
	out := make([]exportSNEntry, 0, len(req.ExportEdge))
	defaultSN := defaultExportSNFromVNet(req)
	for _, exp := range req.ExportEdge {
		sn := strings.TrimSpace(exp.Serial)
		if sn == "" {
			continue
		}
		out = append(out, exportSNEntry{
			SN:        sn,
			Code:      strings.TrimSpace(exp.Code),
			IsDefault: sn == defaultSN,
			Source:    "vnetip",
		})
	}
	r.exportSNList = out
}

// defaultExportSNFromAccGroups derives the server-specified default exit SN.
// Two paths, both requiring Default=true on the group:
//  1. Code cross-reference: group.Code matched against vnetip.exportEdge[].Code
//  2. ExportList: first SN in group.ExportList that appears in vnetip catalog
//
// No vnetip-index-based fallback. Returns false when the server has not
// designated a default or the SN is not yet in the vnetip catalog.
func defaultExportSNFromAccGroups(cfg edgeAccConfigUpdate, vnet edgeVNetIPUpdate) (sn string, code string, ok bool) {
	vnetSNs := make(map[string]struct{}, len(vnet.ExportEdge))
	for _, exp := range vnet.ExportEdge {
		if s := strings.TrimSpace(exp.Serial); s != "" {
			vnetSNs[s] = struct{}{}
		}
	}
	for _, g := range cfg.Groups {
		if !g.Default {
			continue
		}
		gCode := strings.TrimSpace(g.Code)
		// Path 1: code-based cross-reference against vnetip.
		if gCode != "" {
			for _, exp := range vnet.ExportEdge {
				if strings.EqualFold(strings.TrimSpace(exp.Code), gCode) {
					if serial := strings.TrimSpace(exp.Serial); serial != "" {
						return serial, gCode, true
					}
				}
			}
		}
		// Path 2: explicit exportList — first SN present in vnetip.
		for _, entry := range g.ExportList {
			if s := strings.TrimSpace(entry); s != "" {
				if _, inVNet := vnetSNs[s]; inVNet {
					return s, gCode, true
				}
			}
		}
		// Default group found but no matching SN in vnetip yet.
		return "", "", false
	}
	return "", "", false
}

func defaultExportSNFromVNet(req edgeVNetIPUpdate) string {
	first := ""
	bestIndexed := ""
	bestIndex := 0
	for _, exp := range req.ExportEdge {
		sn := strings.TrimSpace(exp.Serial)
		if sn == "" {
			continue
		}
		if first == "" {
			first = sn
		}
		if exp.Index <= 0 {
			continue
		}
		if bestIndexed == "" || exp.Index < bestIndex {
			bestIndexed = sn
			bestIndex = exp.Index
		}
	}
	if bestIndexed != "" {
		return bestIndexed
	}
	return first
}

func (r *routeResolver) clearExportSNList() {
	r.exportMu.Lock()
	r.exportSNList = nil
	r.exportMu.Unlock()
}

func (r *routeResolver) prefetchPrimaryVNetRoute() {
	sn, _, _, ok := r.preferredACCExit()
	if ok {
		go r.prefetchRouteForSN(sn)
	}
}

// Deprecated: SN authority is EDGE_VNET_IP only.
func (r *routeResolver) mergeExportSNsFromACC(groups []edgeAccGroup) {
	_ = groups
}

func (r *routeResolver) applyEdgeAccUpdate(req edgeAccConfigUpdate) (int, error) {
	r.accUpdateMu.Lock()
	defer r.accUpdateMu.Unlock()

	prepared, err := prepareEdgeAccUpdate(req)
	if err != nil {
		return 0, err
	}
	req = prepared
	r.accMu.RLock()
	previous := cloneEdgeAccConfigUpdate(r.accConfig)
	r.accMu.RUnlock()
	r.installEdgeAccUpdate(req)
	if err := r.writeEdgeAccToDisk(req); err != nil {
		r.installEdgeAccUpdate(previous)
		return len(req.Groups), err
	}
	return len(req.Groups), nil
}

func prepareEdgeAccUpdate(req edgeAccConfigUpdate) (edgeAccConfigUpdate, error) {
	req = cloneEdgeAccConfigUpdate(req)
	req.UpdatedAt = time.Now().Format(time.RFC3339Nano)
	if req.VnetIP != nil {
		hostInfof(
			"ACC update embedded vnetIp ignored for SN authority exportCount=%d",
			len(req.VnetIP.ExportEdge),
		)
	}

	out := make([]edgeAccGroup, 0, len(req.Groups))
	for _, g := range req.Groups {
		exp := make([]string, 0, len(g.ExportList))
		for _, one := range g.ExportList {
			v := strings.TrimSpace(one)
			if v == "" {
				continue
			}
			exp = append(exp, v)
		}
		g.ExportList = exp
		out = append(out, g)
	}
	req.Groups = out
	if len(req.Groups) == 0 {
		return edgeAccConfigUpdate{}, errors.New("invalid edge acc payload: empty groups")
	}
	return req, nil
}

func (r *routeResolver) installEdgeAccUpdate(req edgeAccConfigUpdate) {
	r.accMu.Lock()
	r.accConfig = cloneEdgeAccConfigUpdate(req)
	r.accMu.Unlock()
	r.reconcileSelectedACCDevice()
	r.rebuildIPSNCache(edgeVNetIPUpdate{}, req)
	if r.s != nil {
		r.s.notifyACCDeviceListChanged()
	}
}

func summarizeEdgeAcc(req edgeAccConfigUpdate) (groupCount int, selectedSNCount int, firstSN string) {
	groupCount = len(req.Groups)
	for _, g := range req.Groups {
		if sn, ok := firstExportSN(g.ExportList); ok {
			selectedSNCount++
			if firstSN == "" {
				firstSN = sn
			}
		}
	}
	return groupCount, selectedSNCount, firstSN
}

func (r *routeResolver) rebuildIPSNCache(vnetOverride edgeVNetIPUpdate, accOverride edgeAccConfigUpdate) []ipSNCacheEntry {
	_ = accOverride
	items := make([]ipSNCacheEntry, 0, 64)
	now := time.Now()

	vnet := vnetOverride
	if len(vnet.ExportEdge) == 0 {
		r.vnetMu.RLock()
		vnet = r.vnetConfig
		r.vnetMu.RUnlock()
	}
	if len(vnet.ExportEdge) > 0 {
		if mappings, err := buildVNetMappings(vnet.ExportEdge); err == nil {
			for _, m := range mappings {
				for _, pfx := range m.Prefixes {
					items = append(items, ipSNCacheEntry{
						Prefix:    pfx,
						SN:        m.SN,
						ExpiresAt: now.Add(r.s.cfg.ipSNCacheTTL),
					})
				}
			}
		} else {
			hostWarnf("vnet ip-sn cache rebuild failed: exports=%d err=%v", len(vnet.ExportEdge), err)
		}
	}

	sort.SliceStable(items, func(i, j int) bool {
		return items[i].Prefix.Bits() > items[j].Prefix.Bits()
	})
	r.ipSNMu.Lock()
	r.ipSNCache = items
	r.ipSNMu.Unlock()
	return items
}

func (r *routeResolver) buildEntriesFromACCWhiteIP(acc edgeAccConfigUpdate, now time.Time) []ipSNCacheEntry {
	out := make([]ipSNCacheEntry, 0, 64)
	for _, g := range acc.Groups {
		sn, ok := firstExportSN(g.ExportList)
		if !ok {
			continue
		}
		whiteIPFile := strings.TrimSpace(g.WhiteIP)
		if whiteIPFile == "" {
			continue
		}
		prefixes := r.readPrefixesFromACCFile(whiteIPFile)
		for _, pfx := range prefixes {
			out = append(out, ipSNCacheEntry{
				Prefix:    pfx,
				SN:        sn,
				ExpiresAt: now.Add(r.s.cfg.ipSNCacheTTL),
			})
		}
	}
	return out
}

func (r *routeResolver) readPrefixesFromACCFile(name string) []netip.Prefix {
	path := r.resolveACCDataFile(name)
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	lines := strings.Split(string(raw), "\n")
	out := make([]netip.Prefix, 0, len(lines))
	for _, line := range lines {
		v := strings.TrimSpace(line)
		if v == "" || strings.HasPrefix(v, "#") {
			continue
		}
		v = strings.Fields(v)[0]
		if strings.Contains(v, "/") {
			if p, err := netip.ParsePrefix(v); err == nil {
				out = append(out, p)
			}
			continue
		}
		if addr, err := netip.ParseAddr(v); err == nil {
			bits := 32
			if addr.Is6() {
				bits = 128
			}
			out = append(out, netip.PrefixFrom(addr, bits))
		}
	}
	return out
}

func (r *routeResolver) resolveACCDataFile(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if filepath.IsAbs(name) {
		if _, err := os.Stat(name); err == nil {
			return name
		}
		return ""
	}
	candidates := []string{
		filepath.Join(r.s.cfg.runtimeDir, "conf.d", name),
		filepath.Join(r.s.cfg.homeDir, "conf.d", name),
		filepath.Join(r.s.cfg.homeDir, "obc", "turbo", "conf.d", name),
		filepath.Join(r.s.cfg.homeDir, "app", "runtime", "conf.d", name),
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

func primaryExportSNFromACC(cfg edgeAccConfigUpdate) (sn string, group string, ok bool) {
	for _, g := range cfg.Groups {
		if !g.Default {
			continue
		}
		if first, ok := firstExportSN(g.ExportList); ok {
			return first, groupNameOrCode(g), true
		}
	}
	for _, g := range cfg.Groups {
		if first, ok := firstExportSN(g.ExportList); ok {
			return first, groupNameOrCode(g), true
		}
	}
	return "", "", false
}

func buildVNetMappings(exports []edgeVNetIPExport) ([]vnetIPMapping, error) {
	out := make([]vnetIPMapping, 0, len(exports))
	for _, ex := range exports {
		sn := strings.TrimSpace(ex.Serial)
		if sn == "" {
			continue
		}
		prefixes := make([]netip.Prefix, 0, len(ex.ExportIP))
		for _, one := range ex.ExportIP {
			if pfx, ok := parseVNetIPPrefix(one); ok {
				prefixes = append(prefixes, pfx)
			}
		}
		if len(prefixes) == 0 {
			continue
		}
		out = append(out, vnetIPMapping{SN: sn, Prefixes: prefixes})
	}
	if len(out) == 0 {
		return nil, errors.New("vnetip mapping empty")
	}
	return out, nil
}

func parseVNetIPPrefix(raw string) (netip.Prefix, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return netip.Prefix{}, false
	}
	if strings.Contains(raw, "/") {
		pfx, err := netip.ParsePrefix(raw)
		if err != nil {
			return netip.Prefix{}, false
		}
		return pfx, true
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Prefix{}, false
	}
	bits := 32
	if addr.Is6() {
		bits = 128
	}
	return netip.PrefixFrom(addr, bits), true
}

func parseVNetIPLiteral(raw string) (string, netip.Addr, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", netip.Addr{}, false
	}
	if strings.Contains(raw, "/") {
		pfx, err := netip.ParsePrefix(raw)
		if err != nil {
			return "", netip.Addr{}, false
		}
		return pfx.String(), pfx.Addr(), true
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return "", netip.Addr{}, false
	}
	return addr.String(), addr, true
}

func (r *routeResolver) mappingFilePath() string {
	return filepath.Join(r.s.cfg.runtimeDir, "vnetip-mapping.json")
}

func (r *routeResolver) accConfigFilePath() string {
	return filepath.Join(r.s.cfg.runtimeDir, "edge-acc-config.json")
}

func (r *routeResolver) selectedACCDeviceFilePath() string {
	return filepath.Join(r.s.cfg.runtimeDir, "selected-acc-device.json")
}

func (r *routeResolver) accRouteCacheFilePath() string {
	return filepath.Join(r.s.cfg.runtimeDir, "acc-route-cache.json")
}

func legacyRouteResolverSessionFilePaths(runtimeDir string) []string {
	runtimeDir = strings.TrimSpace(runtimeDir)
	if runtimeDir == "" {
		return nil
	}
	return []string{
		filepath.Join(runtimeDir, "selected-acc-device.json"),
		filepath.Join(runtimeDir, "acc-route-cache.json"),
		filepath.Join(runtimeDir, "edge-acc-config.json"),
		filepath.Join(runtimeDir, "vnetip-mapping.json"),
	}
}

func (r *routeResolver) legacySessionFilePaths() []string {
	if r == nil || r.s == nil {
		return nil
	}
	return legacyRouteResolverSessionFilePaths(r.s.cfg.runtimeDir)
}

func (r *routeResolver) clearPersistedSessionFiles() {
	for _, path := range r.legacySessionFilePaths() {
		if strings.TrimSpace(path) == "" {
			continue
		}
		if err := os.Remove(path); err != nil {
			if !os.IsNotExist(err) {
				hostWarnf("route resolver session file clear failed: path=%s err=%v", path, err)
			}
			continue
		}
		hostInfof("route resolver session file cleared: path=%s", path)
	}
}

func (r *routeResolver) currentRegisteredSerial() string {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return strings.TrimSpace(r.s.registeredSerial)
}

func normalizePersistedACCRouteState(state persistedACCRouteState) (persistedACCRouteState, bool) {
	state.RegisteredSerial = strings.TrimSpace(state.RegisteredSerial)
	state.SN = strings.TrimSpace(state.SN)
	state.NEL = strings.TrimSpace(state.NEL)
	state.RouteSource = strings.TrimSpace(state.RouteSource)
	if state.SN == "" || state.NEL == "" {
		return persistedACCRouteState{}, false
	}
	route40, ok := deriveRouteLabelFromNELRaw(state.NEL)
	if !ok || route40 == 0 {
		return persistedACCRouteState{}, false
	}
	state.Route40 = route40
	state.RouteExt = uint8((route40 >> 32) & 0xff)
	state.RouteLabel = uint32(route40 & 0xffffffff)
	if state.UpdatedAt.IsZero() {
		state.UpdatedAt = time.Now()
	}
	return state, true
}

func (r *routeResolver) seedSNNELCache(sn, nel string, now time.Time) {
	sn = strings.TrimSpace(sn)
	nel = strings.TrimSpace(nel)
	if sn == "" || nel == "" {
		return
	}
	expiresAt := now.Add(r.s.cfg.snNELCacheTTL)
	if expiresAt.IsZero() || !expiresAt.After(now) {
		expiresAt = now.Add(accRouteCacheFreshWindow)
	}
	r.snNELMu.Lock()
	r.snNELCache[sn] = snNELCacheEntry{
		NELs:      []string{nel},
		ExpiresAt: expiresAt,
		UpdatedAt: now,
	}
	r.snNELMu.Unlock()
}

func (r *routeResolver) loadPersistedACCRoutesFromDisk() error {
	if store := r.runtimeCacheStore(); store != nil {
		snapshot := store.Snapshot()
		if len(snapshot.Routes) > 0 {
			now := time.Now()
			r.lastGoodRouteMu.Lock()
			defer r.lastGoodRouteMu.Unlock()
			for sn, state := range snapshot.Routes {
				if state.SN == "" {
					state.SN = sn
				}
				normalized, ok := normalizePersistedACCRouteState(state)
				if !ok {
					continue
				}
				r.lastGoodRoutes[normalized.SN] = normalized
				r.accRouteStates[normalized.SN] = accRouteState{
					Status:      string(routeReadyOK),
					NEL:         normalized.NEL,
					Route40:     normalized.Route40,
					RouteExt:    normalized.RouteExt,
					RouteLabel:  normalized.RouteLabel,
					RouteSource: normalized.RouteSource,
					UpdatedAt:   normalized.UpdatedAt,
				}
				r.seedSNNELCache(normalized.SN, normalized.NEL, now)
			}
			hostInfof("runtime cache routes loaded: count=%d path=%s", len(snapshot.Routes), store.Path())
			return nil
		}
	}
	raw, err := os.ReadFile(r.accRouteCacheFilePath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var file persistedACCRouteCacheFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return err
	}
	now := time.Now()
	r.lastGoodRouteMu.Lock()
	defer r.lastGoodRouteMu.Unlock()
	for sn, state := range file.Routes {
		if state.SN == "" {
			state.SN = sn
		}
		normalized, ok := normalizePersistedACCRouteState(state)
		if !ok {
			continue
		}
		r.lastGoodRoutes[normalized.SN] = normalized
		r.accRouteStates[normalized.SN] = accRouteState{
			Status:      string(routeReadyOK),
			NEL:         normalized.NEL,
			Route40:     normalized.Route40,
			RouteExt:    normalized.RouteExt,
			RouteLabel:  normalized.RouteLabel,
			RouteSource: normalized.RouteSource,
			UpdatedAt:   normalized.UpdatedAt,
		}
		r.seedSNNELCache(normalized.SN, normalized.NEL, now)
	}
	if store := r.runtimeCacheStore(); store != nil && len(file.Routes) > 0 {
		if err := store.Update(func(data *runtimeCacheFile) {
			data.Routes = make(map[string]persistedACCRouteState, len(file.Routes))
			for sn, state := range file.Routes {
				data.Routes[sn] = state
			}
			if serial := r.currentRegisteredSerial(); serial != "" {
				data.RegisteredSerial = serial
			}
		}); err != nil {
			hostWarnf("runtime cache route migration failed: legacy=%s err=%v", r.accRouteCacheFilePath(), err)
		} else {
			hostInfof("runtime cache route migration complete: legacy=%s path=%s count=%d", r.accRouteCacheFilePath(), store.Path(), len(file.Routes))
		}
	}
	return nil
}

func (r *routeResolver) writePersistedACCRoutesToDisk() error {
	r.lastGoodRouteMu.RLock()
	file := persistedACCRouteCacheFile{
		Routes: make(map[string]persistedACCRouteState, len(r.lastGoodRoutes)),
	}
	for sn, state := range r.lastGoodRoutes {
		file.Routes[sn] = state
	}
	r.lastGoodRouteMu.RUnlock()
	store := r.runtimeCacheStore()
	if store == nil {
		b, err := json.MarshalIndent(file, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(r.accRouteCacheFilePath(), b, 0o644)
	}
	err := store.Update(func(data *runtimeCacheFile) {
		if len(file.Routes) == 0 {
			data.Routes = nil
			return
		}
		data.Routes = make(map[string]persistedACCRouteState, len(file.Routes))
		for sn, state := range file.Routes {
			data.Routes[sn] = state
		}
		if serial := r.currentRegisteredSerial(); serial != "" {
			data.RegisteredSerial = serial
		}
	})
	if err == nil {
		hostInfof("runtime cache routes updated: count=%d path=%s", len(file.Routes), store.Path())
	}
	return err
}

func (r *routeResolver) rememberLastGoodRoute(target *accTargetRoute) {
	if target == nil {
		return
	}
	registeredSerial := r.currentRegisteredSerial()
	state, ok := normalizePersistedACCRouteState(persistedACCRouteState{
		RegisteredSerial: registeredSerial,
		SN:               target.SN,
		NEL:              target.NEL,
		Route40:          target.Route40,
		RouteExt:         target.RouteExt,
		RouteLabel:       target.RouteLabel,
		RouteSource:      target.Source,
		UpdatedAt:        time.Now(),
	})
	if !ok {
		return
	}
	r.lastGoodRouteMu.Lock()
	r.lastGoodRoutes[state.SN] = state
	r.lastGoodRouteMu.Unlock()
	r.seedSNNELCache(state.SN, state.NEL, state.UpdatedAt)
	if err := r.writePersistedACCRoutesToDisk(); err != nil {
		hostWarnf("persist ACC route cache failed sn=%s err=%v", state.SN, err)
	}
	if r.s != nil {
		r.s.refreshConnectionSnapshot()
	}
}

func (r *routeResolver) lookupLastGoodRouteForSN(sn, group string) (*accTargetRoute, bool) {
	sn = strings.TrimSpace(sn)
	if sn == "" {
		return nil, false
	}
	registeredSerial := r.currentRegisteredSerial()
	if registeredSerial == "" {
		return nil, false
	}
	r.lastGoodRouteMu.RLock()
	state, ok := r.lastGoodRoutes[sn]
	r.lastGoodRouteMu.RUnlock()
	if !ok {
		return nil, false
	}
	normalized, valid := normalizePersistedACCRouteState(state)
	if !valid {
		return nil, false
	}
	if normalized.RegisteredSerial != "" && normalized.RegisteredSerial != registeredSerial {
		return nil, false
	}
	if time.Since(normalized.UpdatedAt) > accRouteCacheFreshWindow {
		return nil, false
	}
	r.seedSNNELCache(normalized.SN, normalized.NEL, time.Now())
	r.setACCDeviceRouteState(normalized.SN, accRouteState{
		Status:      string(routeReadyOK),
		NEL:         normalized.NEL,
		Route40:     normalized.Route40,
		RouteExt:    normalized.RouteExt,
		RouteLabel:  normalized.RouteLabel,
		RouteSource: normalized.RouteSource,
		UpdatedAt:   normalized.UpdatedAt,
	})
	hostInfof(
		"ACC route cache hit sn=%s nel=%s route40=%d age=%s",
		normalized.SN,
		normalized.NEL,
		normalized.Route40,
		time.Since(normalized.UpdatedAt).Round(time.Millisecond),
	)
	return &accTargetRoute{
		SN:         normalized.SN,
		NEL:        normalized.NEL,
		Route40:    normalized.Route40,
		RouteExt:   normalized.RouteExt,
		RouteLabel: normalized.RouteLabel,
		Source:     "acc-route-cache",
		Group:      group,
		UpdatedAt:  normalized.UpdatedAt,
	}, true
}

func (r *routeResolver) writeVNetIPUpdateToDisk(req edgeVNetIPUpdate) error {
	store := r.runtimeCacheStore()
	if store == nil {
		b, err := json.MarshalIndent(req, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(r.mappingFilePath(), b, 0o644)
	}
	err := store.Update(func(data *runtimeCacheFile) {
		vnet := req
		data.VNetIP = &vnet
		if serial := r.currentRegisteredSerial(); serial != "" {
			data.RegisteredSerial = serial
		}
	})
	if err == nil {
		hostInfof("runtime cache updated from server push: section=vnetip exports=%d path=%s", len(req.ExportEdge), store.Path())
	}
	return err
}

func (r *routeResolver) readVNetIPUpdateFromDisk() (edgeVNetIPUpdate, error) {
	if store := r.runtimeCacheStore(); store != nil {
		snapshot := store.Snapshot()
		if snapshot.VNetIP != nil {
			return *snapshot.VNetIP, nil
		}
	}
	raw, err := os.ReadFile(r.mappingFilePath())
	if err != nil {
		return edgeVNetIPUpdate{}, err
	}
	var req edgeVNetIPUpdate
	if err := json.Unmarshal(raw, &req); err != nil {
		return edgeVNetIPUpdate{}, err
	}
	if store := r.runtimeCacheStore(); store != nil {
		if err := store.Update(func(data *runtimeCacheFile) {
			vnet := req
			data.VNetIP = &vnet
			if serial := r.currentRegisteredSerial(); serial != "" {
				data.RegisteredSerial = serial
			}
		}); err != nil {
			hostWarnf("runtime cache vnetip migration failed: legacy=%s err=%v", r.mappingFilePath(), err)
		} else {
			hostInfof("runtime cache vnetip migration complete: legacy=%s path=%s exports=%d", r.mappingFilePath(), store.Path(), len(req.ExportEdge))
		}
	}
	return req, nil
}

func (r *routeResolver) loadVNetIPMappingsFromDisk() error {
	req, err := r.readVNetIPUpdateFromDisk()
	if err != nil {
		hostInfof("VNET debug load vnetip failed file=%s err=%v", debugDescribeFile(r.mappingFilePath()), err)
		return err
	}
	r.restoreVNetConfigForReload(req)
	hostInfof(
		"VNET debug load vnetip file=%s exportCount=%d err=%v",
		debugDescribeFile(r.mappingFilePath()),
		len(req.ExportEdge),
		nil,
	)
	return nil
}

func (r *routeResolver) writeEdgeAccToDisk(req edgeAccConfigUpdate) error {
	store := r.runtimeCacheStore()
	if store == nil {
		b, err := json.MarshalIndent(req, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(r.accConfigFilePath(), b, 0o644); err != nil {
			return err
		}
		_ = os.Remove(r.accConfigFilePath() + ".pending")
		return nil
	}
	err := store.Update(func(data *runtimeCacheFile) {
		acc := cloneEdgeAccConfigUpdate(req)
		data.AccConfig = &acc
		data.ActiveAccGeneration = r.accGeneration(req)
		data.PendingAccConfig = nil
		data.PendingAccGeneration = 0
		if serial := r.currentRegisteredSerial(); serial != "" {
			data.RegisteredSerial = serial
		}
	})
	if err == nil {
		hostInfof("runtime cache updated from server push: section=acc groups=%d path=%s", len(req.Groups), store.Path())
	}
	return err
}

func (r *routeResolver) writePendingEdgeAccToDisk(req edgeAccConfigUpdate, generation uint64) error {
	store := r.runtimeCacheStore()
	if store == nil {
		b, err := json.MarshalIndent(req, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(r.accConfigFilePath()+".pending", b, 0o644)
	}
	return store.Update(func(data *runtimeCacheFile) {
		pending := cloneEdgeAccConfigUpdate(req)
		data.PendingAccConfig = &pending
		data.PendingAccGeneration = generation
		if serial := r.currentRegisteredSerial(); serial != "" {
			data.RegisteredSerial = serial
		}
	})
}

func (r *routeResolver) commitPendingEdgeAccToDisk(req edgeAccConfigUpdate, generation uint64) error {
	store := r.runtimeCacheStore()
	if store == nil {
		if err := r.writeEdgeAccToDisk(req); err != nil {
			return err
		}
		_ = os.Remove(r.accConfigFilePath() + ".pending")
		return nil
	}
	return store.Update(func(data *runtimeCacheFile) {
		active := cloneEdgeAccConfigUpdate(req)
		data.AccConfig = &active
		data.ActiveAccGeneration = generation
		data.PendingAccConfig = nil
		data.PendingAccGeneration = 0
		if serial := r.currentRegisteredSerial(); serial != "" {
			data.RegisteredSerial = serial
		}
	})
}

func (r *routeResolver) clearPendingEdgeAccFromDisk() error {
	store := r.runtimeCacheStore()
	if store == nil {
		if err := os.Remove(r.accConfigFilePath() + ".pending"); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return store.Update(func(data *runtimeCacheFile) {
		data.PendingAccConfig = nil
		data.PendingAccGeneration = 0
	})
}

func (r *routeResolver) accGeneration(req edgeAccConfigUpdate) uint64 {
	_, generation, err := r.currentExitTargetsForACC(req)
	if err != nil {
		return 0
	}
	return generation
}

func (r *routeResolver) readEdgeAccFromDisk() (edgeAccConfigUpdate, error) {
	if store := r.runtimeCacheStore(); store != nil {
		snapshot := store.Snapshot()
		if snapshot.AccConfig != nil {
			return *snapshot.AccConfig, nil
		}
	}
	raw, err := os.ReadFile(r.accConfigFilePath())
	if err != nil {
		return edgeAccConfigUpdate{}, err
	}
	var req edgeAccConfigUpdate
	if err := json.Unmarshal(raw, &req); err != nil {
		return edgeAccConfigUpdate{}, err
	}
	if store := r.runtimeCacheStore(); store != nil {
		if err := store.Update(func(data *runtimeCacheFile) {
			acc := req
			data.AccConfig = &acc
			if serial := r.currentRegisteredSerial(); serial != "" {
				data.RegisteredSerial = serial
			}
		}); err != nil {
			hostWarnf("runtime cache acc migration failed: legacy=%s err=%v", r.accConfigFilePath(), err)
		} else {
			hostInfof("runtime cache acc migration complete: legacy=%s path=%s groups=%d", r.accConfigFilePath(), store.Path(), len(req.Groups))
		}
	}
	return req, nil
}

func (r *routeResolver) loadEdgeAccConfigFromDisk() error {
	req, err := r.readEdgeAccFromDisk()
	if err != nil {
		//#region debug-point acc-device-ui-empty-startup
		hostInfof("ACC debug load edge acc failed file=%s err=%v", debugDescribeFile(r.accConfigFilePath()), err)
		//#endregion
		return err
	}
	_, err = r.applyEdgeAccUpdate(req)
	//#region debug-point acc-device-ui-empty-startup
	hostInfof(
		"ACC debug load edge acc file=%s groupCount=%d err=%v",
		debugDescribeFile(r.accConfigFilePath()),
		len(req.Groups),
		err,
	)
	//#endregion
	return err
}

func (r *routeResolver) ListACCDevices() accDeviceListData {
	catalog, defaultSN := r.buildACCDeviceCatalog()
	selectedSN, _ := r.GetSelectedACCSN()
	devices := make([]accDeviceItem, 0, len(catalog))
	for _, desc := range catalog {
		item := accDeviceItem{
			SN:         desc.SN,
			Code:       desc.Code,
			IsDefault:  desc.IsDefault,
			IsSelected: desc.SN == selectedSN,
			Source:     desc.Source,
		}
		if state, ok := r.lookupACCDeviceRouteState(desc.SN); ok {
			item.RouteStatus = state.Status
			item.Route40 = state.Route40
			item.RouteExt = state.RouteExt
			item.RouteLabel = state.RouteLabel
			item.RouteSource = state.RouteSource
			item.Error = state.Error
			item.UpdatedAt = state.UpdatedAt
		} else if desc.SN == selectedSN {
			item.RouteStatus = string(routeReadyPending)
		}
		devices = append(devices, item)
	}
	sort.SliceStable(devices, func(i, j int) bool {
		left := deviceSortRank(devices[i], selectedSN)
		right := deviceSortRank(devices[j], selectedSN)
		if left != right {
			return left < right
		}
		if devices[i].Code != devices[j].Code {
			return devices[i].Code < devices[j].Code
		}
		return devices[i].SN < devices[j].SN
	})
	r.accMu.RLock()
	accGroupCount := len(r.accConfig.Groups)
	r.accMu.RUnlock()
	r.vnetMu.RLock()
	vnetExportCount := len(r.vnetConfig.ExportEdge)
	r.vnetMu.RUnlock()
	//#region debug-point acc-device-ui-empty-api
	hostInfof(
		"ACC debug list devices runtimeDir=%s edgeAccFile=%s vnetFile=%s accGroups=%d vnetExports=%d catalog=%d selectedSN=%s defaultSN=%s",
		r.s.cfg.runtimeDir,
		debugDescribeFile(r.accConfigFilePath()),
		debugDescribeFile(r.mappingFilePath()),
		accGroupCount,
		vnetExportCount,
		len(devices),
		selectedSN,
		defaultSN,
	)
	//#endregion
	return accDeviceListData{
		SelectedSN: selectedSN,
		DefaultSN:  defaultSN,
		UpdatedAt:  time.Now(),
		Devices:    devices,
	}
}

func debugDescribeFile(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return path + ":missing"
		}
		return fmt.Sprintf("%s:error:%v", path, err)
	}
	return fmt.Sprintf("%s:exists:%d", path, info.Size())
}

func deviceSortRank(item accDeviceItem, selectedSN string) int {
	switch {
	case item.SN == selectedSN && selectedSN != "":
		return 0
	case item.IsDefault:
		return 1
	default:
		return 2
	}
}

func (r *routeResolver) SetSelectedACCSN(sn string) error {
	sn = strings.TrimSpace(sn)
	if sn == "" {
		return errors.New("selected sn is empty")
	}
	catalog, _ := r.buildACCDeviceCatalog()
	desc, ok := catalog[sn]
	if !ok {
		return fmt.Errorf("selected sn not found: %s", sn)
	}
	prevSN, _ := r.GetSelectedACCSN()
	now := time.Now()
	r.selectedAccMu.Lock()
	r.selectedAccSN = sn
	r.selectedAccAt = now
	r.selectedAccMu.Unlock()
	if err := r.writeSelectedACCDeviceToDisk(selectedACCDeviceState{
		SelectedSN: sn,
		UpdatedAt:  now,
	}); err != nil {
		return err
	}
	hostInfof(
		"ACC selection updated prevSN=%s nextSN=%s code=%s source=%s persisted=%s",
		prevSN,
		sn,
		desc.Code,
		desc.Source,
		r.selectedACCDeviceFilePath(),
	)
	if r.s != nil {
		r.s.refreshConnectionSnapshot()
	}
	go r.prefetchRouteForSN(sn)
	return nil
}

func (r *routeResolver) ResetSelectedACCSN() error {
	prevSN, _ := r.GetSelectedACCSN()
	r.selectedAccMu.Lock()
	r.selectedAccSN = ""
	r.selectedAccAt = time.Time{}
	r.selectedAccMu.Unlock()
	if err := r.writeSelectedACCDeviceToDisk(selectedACCDeviceState{}); err != nil {
		return err
	}
	hostInfof("ACC selection reset prevSN=%s path=%s", prevSN, r.s.runtimeCacheFilePath())
	if r.s != nil {
		r.s.refreshConnectionSnapshot()
	}
	return nil
}

func (r *routeResolver) GetSelectedACCSN() (string, time.Time) {
	r.selectedAccMu.RLock()
	defer r.selectedAccMu.RUnlock()
	return r.selectedAccSN, r.selectedAccAt
}

func (r *routeResolver) buildACCDeviceCatalog() (map[string]accDeviceDescriptor, string) {
	r.vnetMu.RLock()
	vnet := r.vnetConfig
	r.vnetMu.RUnlock()

	r.accMu.RLock()
	acc := r.accConfig
	r.accMu.RUnlock()

	accGroupByCode := make(map[string]edgeAccGroup)
	accGroupBySN := make(map[string]edgeAccGroup)
	for _, g := range acc.Groups {
		if code := strings.ToLower(strings.TrimSpace(g.Code)); code != "" {
			accGroupByCode[code] = g
		}
		for _, sn := range g.ExportList {
			if sn = strings.TrimSpace(sn); sn != "" {
				accGroupBySN[sn] = g
			}
		}
	}

	// Build catalog from vnetip entries, constrained by the current server ACC
	// groups once they are available. This keeps the UI list aligned with the
	// active server mode while still allowing early vnetip-only warmup.
	catalog := make(map[string]accDeviceDescriptor)
	for _, exp := range vnet.ExportEdge {
		sn := strings.TrimSpace(exp.Serial)
		if sn == "" {
			continue
		}
		code := strings.TrimSpace(exp.Code)
		var group edgeAccGroup
		groupMatched := false
		if len(acc.Groups) > 0 {
			if g, ok := accGroupBySN[sn]; ok {
				group = g
				groupMatched = true
			} else if g, ok := accGroupByCode[strings.ToLower(code)]; ok {
				group = g
				groupMatched = true
			}
			if !groupMatched {
				continue
			}
		}
		desc := catalog[sn]
		desc.SN = sn
		desc.Source = "vnetip"
		desc.Code = code
		if strings.TrimSpace(group.Code) != "" {
			desc.Code = strings.TrimSpace(group.Code)
		}
		desc.GroupLabel = desc.Code
		if groupMatched {
			if label := groupNameOrCode(group); label != "" {
				desc.GroupLabel = label
			}
		}
		catalog[sn] = desc
	}

	// The server-specified default is the only source of IsDefault; vnetip
	// index-based defaults are intentionally not used.
	defaultSN, _, _ := defaultExportSNFromAccGroups(acc, vnet)
	for sn, desc := range catalog {
		desc.IsDefault = sn == defaultSN
		catalog[sn] = desc
	}

	if _, ok := catalog[defaultSN]; defaultSN != "" && !ok {
		defaultSN = ""
	}
	hostInfof(
		"ACC catalog authority=vnetip exports=%d catalog=%d defaultSN=%s",
		len(vnet.ExportEdge),
		len(catalog),
		defaultSN,
	)
	return catalog, defaultSN
}

func (r *routeResolver) getPreferredExportSN(cfg edgeAccConfigUpdate) (sn string, group string, source string, ok bool) {
	// Priority 1: user explicitly selected a device.
	selectedSN, _ := r.GetSelectedACCSN()
	if selectedSN != "" {
		catalog, _ := r.buildACCDeviceCatalog()
		if desc, exists := catalog[selectedSN]; exists {
			group = desc.GroupLabel
			if group == "" {
				group = desc.Code
			}
			return selectedSN, group, "user-selected", true
		}
	}

	// Priority 2: server-specified default — groups[default=true].code matched
	// against vnetip.exportEdge[].code. No local fallback: if the server did
	// not designate a default, we return nothing.
	r.vnetMu.RLock()
	vnet := r.vnetConfig
	r.vnetMu.RUnlock()
	if accSN, accCode, accOK := defaultExportSNFromAccGroups(cfg, vnet); accOK {
		catalog, _ := r.buildACCDeviceCatalog()
		if desc, exists := catalog[accSN]; exists {
			group = desc.GroupLabel
			if group == "" {
				group = accCode
			}
			return accSN, group, "acc-default", true
		}
	}

	return "", "", "", false
}

func (r *routeResolver) preferredACCExit() (sn string, group string, source string, ok bool) {
	r.accMu.RLock()
	cfg := r.accConfig
	r.accMu.RUnlock()
	return r.getPreferredExportSN(cfg)
}

func (r *routeResolver) lookupACCDeviceRouteState(sn string) (accRouteState, bool) {
	r.accRouteStateMu.RLock()
	defer r.accRouteStateMu.RUnlock()
	state, ok := r.accRouteStates[sn]
	return state, ok
}

func (r *routeResolver) setACCDeviceRouteState(sn string, state accRouteState) {
	r.accRouteStateMu.Lock()
	r.accRouteStates[sn] = state
	r.accRouteStateMu.Unlock()
}

func (r *routeResolver) prefetchRouteForSN(sn string) {
	sn = strings.TrimSpace(sn)
	if sn == "" {
		return
	}
	hostInfof("ACC route prefetch start sn=%s", sn)
	r.setACCDeviceRouteState(sn, accRouteState{
		Status:    string(routeReadyPending),
		UpdatedAt: time.Now(),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	nels, source, err := r.resolveNELBySN(ctx, sn)
	if err != nil {
		_, state, classifiedErr := classifyPrimaryACCRemoteRouteError(err)
		hostWarnf("ACC route prefetch failed sn=%s state=%s err=%v", sn, state, classifiedErr)
		r.setACCDeviceRouteState(sn, accRouteState{
			Status:    string(state),
			Error:     classifiedErr.Error(),
			UpdatedAt: time.Now(),
		})
		return
	}
	if len(nels) == 0 {
		hostWarnf("ACC route prefetch empty nels sn=%s", sn)
		r.setACCDeviceRouteState(sn, accRouteState{
			Status:    string(routeReadyPending),
			Error:     "empty nels",
			UpdatedAt: time.Now(),
		})
		return
	}
	dstNEL := strings.TrimSpace(nels[0])
	route40, ok := nelAddrToRouteLabel(dstNEL)
	if !ok || route40 == 0 {
		hostWarnf("ACC route prefetch invalid route label sn=%s nel=%s", sn, dstNEL)
		r.setACCDeviceRouteState(sn, accRouteState{
			Status:    string(routeReadyFailed),
			NEL:       dstNEL,
			Error:     fmt.Sprintf("invalid nel for route label: %q", dstNEL),
			UpdatedAt: time.Now(),
		})
		return
	}
	hostInfof(
		"ACC route prefetch success sn=%s nel=%s route40=%d routeLabel=%d routeExt=%d source=%s",
		sn,
		dstNEL,
		route40,
		uint32(route40&0xffffffff),
		uint8((route40>>32)&0xff),
		source,
	)
	r.setACCDeviceRouteState(sn, accRouteState{
		Status:      string(routeReadyOK),
		NEL:         dstNEL,
		Route40:     route40,
		RouteExt:    uint8((route40 >> 32) & 0xff),
		RouteLabel:  uint32(route40 & 0xffffffff),
		RouteSource: source,
		UpdatedAt:   time.Now(),
	})
	r.rememberLastGoodRoute(&accTargetRoute{
		SN:         sn,
		NEL:        dstNEL,
		Route40:    route40,
		RouteExt:   uint8((route40 >> 32) & 0xff),
		RouteLabel: uint32(route40 & 0xffffffff),
		Source:     source,
		UpdatedAt:  time.Now(),
	})
	if r.s != nil {
		r.s.refreshConnectionSnapshot()
		r.s.wakeRouteFinalize("acc-route-ready")
	}
}

func (r *routeResolver) reconcileSelectedACCDevice() {
	selectedSN, _ := r.GetSelectedACCSN()
	catalog, defaultSN := r.buildACCDeviceCatalog()

	// If the user has a selection, only clear it when it disappears from
	// the catalog — don't override an explicit user choice.
	if selectedSN != "" {
		if _, ok := catalog[selectedSN]; !ok {
			hostWarnf("selected ACC device disappeared; resetting selection sn=%s", selectedSN)
			_ = r.ResetSelectedACCSN()
		}
		return
	}

	// No user selection: log if the server-specified default (acc-default) is
	// available so callers can observe the authoritative preferred SN.
	if defaultSN != "" {
		hostInfof("reconcileSelectedACCDevice: acc-default sn=%s will be used as preferred exit", defaultSN)
	} else {
		hostInfof("reconcileSelectedACCDevice: no server-specified default exit available")
	}
}

func (r *routeResolver) writeSelectedACCDeviceToDisk(state selectedACCDeviceState) error {
	store := r.runtimeCacheStore()
	if store == nil {
		b, err := json.MarshalIndent(state, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(r.selectedACCDeviceFilePath(), b, 0o644)
	}
	err := store.Update(func(data *runtimeCacheFile) {
		selected := state
		if strings.TrimSpace(selected.SelectedSN) == "" {
			data.SelectedAcc = nil
		} else {
			data.SelectedAcc = &selected
		}
		if serial := r.currentRegisteredSerial(); serial != "" {
			data.RegisteredSerial = serial
		}
	})
	if err == nil {
		hostInfof("runtime cache selected acc updated: sn=%s path=%s", strings.TrimSpace(state.SelectedSN), store.Path())
	}
	return err
}

func (r *routeResolver) loadSelectedACCDeviceFromDisk() error {
	if store := r.runtimeCacheStore(); store != nil {
		snapshot := store.Snapshot()
		if snapshot.SelectedAcc != nil {
			state := *snapshot.SelectedAcc
			state.SelectedSN = strings.TrimSpace(state.SelectedSN)
			if state.SelectedSN == "" {
				return nil
			}
			r.restoreSelectedACCStateIfValid(state, "runtime-cache")
			return nil
		}
	}
	raw, err := os.ReadFile(r.selectedACCDeviceFilePath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var state selectedACCDeviceState
	if err := json.Unmarshal(raw, &state); err != nil {
		return err
	}
	state.SelectedSN = strings.TrimSpace(state.SelectedSN)
	if state.SelectedSN == "" {
		return nil
	}
	if store := r.runtimeCacheStore(); store != nil {
		if err := store.Update(func(data *runtimeCacheFile) {
			selected := state
			data.SelectedAcc = &selected
			if serial := r.currentRegisteredSerial(); serial != "" {
				data.RegisteredSerial = serial
			}
		}); err != nil {
			hostWarnf("runtime cache selected acc migration failed: legacy=%s err=%v", r.selectedACCDeviceFilePath(), err)
		} else {
			hostInfof("runtime cache selected acc migration complete: legacy=%s path=%s sn=%s", r.selectedACCDeviceFilePath(), store.Path(), state.SelectedSN)
		}
	}
	r.restoreSelectedACCStateIfValid(state, "legacy-file")
	return nil
}

func (r *routeResolver) restoreSelectedACCStateIfValid(state selectedACCDeviceState, source string) {
	state.SelectedSN = strings.TrimSpace(state.SelectedSN)
	if state.SelectedSN == "" {
		return
	}
	catalog, _ := r.buildACCDeviceCatalog()
	if _, ok := catalog[state.SelectedSN]; !ok {
		hostWarnf("selected ACC device ignored: source=%s sn=%s reason=not_in_acc_catalog", source, state.SelectedSN)
		if err := r.writeSelectedACCDeviceToDisk(selectedACCDeviceState{}); err != nil {
			hostWarnf("selected ACC device clear failed: source=%s sn=%s err=%v", source, state.SelectedSN, err)
		}
		return
	}
	r.selectedAccMu.Lock()
	r.selectedAccSN = state.SelectedSN
	r.selectedAccAt = state.UpdatedAt
	r.selectedAccMu.Unlock()
	if r.s != nil {
		r.s.refreshConnectionSnapshot()
	}
	if _, ok := r.lookupLastGoodRouteForSN(state.SelectedSN, ""); !ok {
		go r.prefetchRouteForSN(state.SelectedSN)
	}
}
